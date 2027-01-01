package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"time"

	"typetype.dev/server/internal/aac"
	"typetype.dev/server/internal/captions"
	"typetype.dev/server/internal/plugins"
)

const answerWithin = 8 * time.Second

// audio gives the plugin one AAC file as a piece of a video and prints what it wants silenced.
func audio(ctx context.Context, wasm []byte, settings map[string]any, acct plugins.AccountRef, args []string, captionsPath string, log *slog.Logger, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("audio needs an AAC file, as ffmpeg -i in.m4a -c:a copy out.aac writes")
	}
	sound, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	ms, ok := aac.DurationMs(sound)
	if !ok {
		return fmt.Errorf("%s is not an AAC stream in ADTS", args[0])
	}
	clip := plugins.AudioClip{VideoURL: "https://example.org/video", Piece: 1, EndMs: ms, Waiting: true}
	if len(args) > 1 {
		if clip.StartMs, err = strconv.ParseInt(args[1], 10, 64); err != nil {
			return errors.New("the start is a number of milliseconds")
		}
		clip.EndMs += clip.StartMs
	}
	piece := plugins.Piece{Sound: sound}
	if captionsPath != "" {
		vtt, err := os.ReadFile(captionsPath)
		if err != nil {
			return err
		}
		track := captions.Read(vtt)
		piece.Captions = func(context.Context) (captions.Track, bool) { return track, len(track.Words) > 0 }
	}
	sb, err := plugins.NewSandbox(ctx, wasm, settings, acct, nil, os.Getenv("TYPETYPE_PLUGIN_CACHE"), log, nil)
	if err != nil {
		return err
	}
	defer sb.Close()
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	mute, err := sb.Hear(ctx, clip, piece)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "%d ms of sound heard in %s\n", ms, time.Since(started).Round(time.Millisecond))
	return json.NewEncoder(stdout).Encode(plugins.AudioAnswer{Mute: append([]plugins.Moment{}, mute...)})
}
