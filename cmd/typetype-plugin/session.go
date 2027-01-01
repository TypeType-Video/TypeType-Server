package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/plugins"
)

// session runs the plugin as the server would for one user for wait: the playback event, then every socket message
// and timer it leads to, each printed as it happens.
func session(ctx context.Context, wasm []byte, settings map[string]any, acct plugins.AccountRef, gateway, history string,
	wait time.Duration, args []string, log *slog.Logger, stdout io.Writer) error {
	ev, err := playbackEvent(args)
	if err != nil {
		return err
	}
	gateways := map[string]string{}
	if gateway != "" {
		host, addr, ok := strings.Cut(gateway, "=")
		if !ok || host == "" || addr == "" {
			return errors.New("gateway is host=127.0.0.1:port")
		}
		gateways[host] = addr
	}
	var past []plugins.HistoryItem
	if history != "" {
		b, err := os.ReadFile(history)
		if err == nil {
			err = json.Unmarshal(b, &past)
		}
		if err != nil {
			return fmt.Errorf("history: %w", err)
		}
	}
	var mu sync.Mutex
	done := false
	trace := func(fn string, took time.Duration, err *plugins.Error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case done:
			return
		case err != nil:
			fmt.Fprintf(stdout, "%s failed in %s: %s (%s): %s\n", fn, took.Round(time.Millisecond), err.Code, err.Source, err.Detail)
		default:
			fmt.Fprintf(stdout, "%s ok in %s\n", fn, took.Round(time.Millisecond))
		}
	}
	sb, err := plugins.NewSandbox(ctx, wasm, settings, acct, gateways, os.Getenv("TYPETYPE_PLUGIN_CACHE"), log, trace)
	if err != nil {
		return err
	}
	sb.History(past)
	sb.Playback(ev)
	time.Sleep(wait)
	sb.Close()
	mu.Lock()
	done = true
	mu.Unlock()
	return nil
}

func playbackEvent(args []string) (plugins.PlaybackEvent, error) {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	state := arg(0)
	if state != plugins.StatePlaying && state != plugins.StatePaused && state != plugins.StateStopped {
		return plugins.PlaybackEvent{}, errors.New("playback needs playing, paused or stopped")
	}
	return plugins.PlaybackEvent{Session: "test", State: state, VideoURL: arg(1), Title: arg(2), At: time.Now().UnixMilli()}, nil
}
