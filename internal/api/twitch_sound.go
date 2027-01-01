package api

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/aac"
	"typetype.dev/server/internal/plugins"
)

const (
	vodIdle = 15 * time.Minute
	// vodPiecesAhead is about a minute: Twitch has no captions to fall back on, so a service that is late, or fails
	// once, still has time before the player asks.
	vodPiecesAhead = 6
	vodPiecesBack  = 2
	vodFetch       = 10 * time.Second
	vodListAgain   = 5 * time.Second
	maxVodPlaylist = 8 << 20
	vodSoundsKept  = 10
)

var vodPlaylistURI = regexp.MustCompile(`URI="([^"]+)"`)

// vodSounds follows the Twitch VODs of the users who have a plugin that hears what they play. Their segments go through
// the server, which silences them; everybody else gets theirs from the live service as before.
type vodSounds struct {
	ears ears
	live *twitch
	sign func(id, raw string) string
	mu   sync.Mutex
	byID map[string]*vodHearing
}

func newVodSounds(live *twitch, e ears, sign func(id, raw string) string) *vodSounds {
	return &vodSounds{ears: e, live: live, sign: sign, byID: map[string]*vodHearing{}}
}

// vodLink is what a signed link says: whose VOD it is, and the query of its audio rendition.
type vodLink struct {
	User  string `json:"u"`
	Video string `json:"v"`
	Audio string `json:"a"`
}

// of returns what is heard of a VOD, and forgets the ones nobody plays anymore.
func (v *vodSounds) of(link vodLink) *vodHearing {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()
	for id, h := range v.byID {
		if now.Sub(h.used) > vodIdle {
			delete(v.byID, id)
		}
	}
	id := link.User + "\x00" + link.Video
	h := v.byID[id]
	if h == nil {
		h = &vodHearing{live: v.live, video: link.Video, at: -1, sounds: map[string][]byte{}, clocks: map[int]vodClock{}}
		h.listening = listening{ears: v.ears, user: link.User, src: h, heard: map[int]*piece{}}
		v.byID[id] = h
	}
	h.used = now
	h.pieces.Lock()
	h.audio = link.Audio
	h.pieces.Unlock()
	return h
}

// vodPiece is a segment of the audio rendition: every other rendition is cut at the same times.
type vodPiece struct {
	init, file     string
	startMs, endMs int64
}

type vodHearing struct {
	listening
	live  *twitch
	video string
	used  time.Time

	pieces sync.Mutex
	audio  string
	list   []vodPiece
	ended  bool
	read   time.Time
	at     int
	jumped bool
	sounds map[string][]byte
	clocks map[int]vodClock
}

// vodClock reads the sound of a piece, and says when its first frame plays on the clock every rendition shares.
type vodClock struct {
	stream aac.Stream
	first  int64
}

// ask notes the piece the player wants, and has the next ones heard before it does. One that does not follow the last
// is where the player starts, or jumped to.
func (h *vodHearing) ask(seq int) {
	h.pieces.Lock()
	h.jumped = seq != h.at && seq != h.at+1
	h.at = seq
	h.pieces.Unlock()
	h.listen(seq)
	for next := seq + 1; next <= seq+vodPiecesAhead; next++ {
		h.listen(next)
	}
}

func (h *vodHearing) due(seq int) bool {
	h.pieces.Lock()
	defer h.pieces.Unlock()
	return h.jumped && seq == h.at
}

func (h *vodHearing) take(seq int) (clip plugins.AudioClip, sound plugins.Piece, got taken) {
	h.pieces.Lock()
	wanted := seq >= h.at-vodPiecesBack && seq <= h.at+vodPiecesAhead
	h.pieces.Unlock()
	if !wanted {
		return clip, sound, takenLater
	}
	ctx, cancel := context.WithTimeout(context.Background(), vodFetch)
	defer cancel()
	p, before, ok := h.find(ctx, seq)
	if !ok {
		return clip, sound, takenLater
	}
	clip = plugins.AudioClip{VideoURL: "https://www.twitch.tv/videos/" + h.video, Piece: seq, StartMs: p.startMs, EndMs: p.endMs,
		Waiting: h.due(seq)}
	var lead []byte
	if before != nil {
		if s, data, first, err := h.stream(ctx, *before); err == nil {
			length := before.endMs - before.startMs
			if stream, from := s.ADTS(nil, data, first+length-soundLeadMs); len(stream) > 0 {
				lead, clip.LeadMs = stream, min(max(first+length-from, 0), length)
			}
		}
	}
	s, data, first, err := h.stream(ctx, p)
	if errors.Is(err, errNoSound) {
		return clip, sound, takenNothing
	}
	if err != nil {
		return clip, sound, takenLater
	}
	h.pieces.Lock()
	h.clocks[seq] = vodClock{s, first}
	h.pieces.Unlock()
	stream, _ := s.ADTS(lead, data, 0)
	return clip, plugins.Piece{Sound: stream}, takenSound
}

var errNoSound = errors.New("no sound to hear")

// stream fetches a piece of the audio rendition and returns it with what reads it, and the time of its first frame.
func (h *vodHearing) stream(ctx context.Context, p vodPiece) (s aac.Stream, data []byte, first int64, err error) {
	var init []byte
	if p.init != "" {
		if init, err = h.fetch(ctx, p.init); err != nil {
			return nil, nil, 0, err
		}
	}
	if data, err = h.fetch(ctx, p.file); err != nil {
		return nil, nil, 0, err
	}
	s, ok := aac.NewStream(init)
	if !ok {
		return nil, nil, 0, errNoSound
	}
	stream, first := s.ADTS(nil, data, 0)
	if stream == nil {
		return nil, nil, 0, errNoSound
	}
	return s, data, first, nil
}

func (h *vodHearing) cached(file string) []byte {
	h.pieces.Lock()
	defer h.pieces.Unlock()
	return h.sounds[file]
}

func (h *vodHearing) fetch(ctx context.Context, file string) ([]byte, error) {
	if b := h.cached(file); b != nil {
		return b, nil
	}
	b, err := h.live.hls(ctx, file, maxVodPlaylist)
	if err != nil {
		return nil, err
	}
	h.pieces.Lock()
	defer h.pieces.Unlock()
	if len(h.sounds) >= vodSoundsKept {
		clear(h.sounds)
	}
	h.sounds[file] = b
	return b, nil
}

// find returns a piece and the one before it. The playlist of a VOD still recording grows, so it is read again when it
// is too short.
func (h *vodHearing) find(ctx context.Context, seq int) (p vodPiece, before *vodPiece, ok bool) {
	h.pieces.Lock()
	list, audio, stale := h.list, h.audio, !h.ended && time.Since(h.read) > vodListAgain
	h.pieces.Unlock()
	if seq >= len(list) && stale {
		master, err := h.live.hls(ctx, "master.m3u8?"+audio, maxVodPlaylist)
		if err != nil {
			return p, nil, false
		}
		variant := ""
		for line := range strings.Lines(string(master)) {
			if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
				variant = line
			}
		}
		body, err := h.live.hls(ctx, variant, maxVodPlaylist)
		if variant == "" || err != nil {
			return p, nil, false
		}
		var ended bool
		list, ended = vodPieces(body)
		h.pieces.Lock()
		h.list, h.ended, h.read = list, ended, time.Now()
		h.pieces.Unlock()
	}
	if seq < 0 || seq >= len(list) {
		return p, nil, false
	}
	if seq > 0 {
		before = &list[seq-1]
	}
	return list[seq], before, true
}

func vodPieces(playlist []byte) (out []vodPiece, ended bool) {
	var init string
	var at, length float64
	for line := range strings.Lines(string(playlist)) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			if m := vodPlaylistURI.FindStringSubmatch(line); m != nil {
				init = m[1]
			}
		case strings.HasPrefix(line, "#EXTINF:"):
			n, _, _ := strings.Cut(line[len("#EXTINF:"):], ",")
			length, _ = strconv.ParseFloat(n, 64)
		case line == "#EXT-X-ENDLIST":
			ended = true
		case line != "" && line[0] != '#':
			out = append(out, vodPiece{init: init, file: line, startMs: int64(at * 1000), endMs: int64((at + length) * 1000)})
			at += length
		}
	}
	return out, ended
}
