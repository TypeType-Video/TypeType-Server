package api

import (
	"context"
	"sync"
	"time"

	"typetype.dev/server/internal/aac"
	"typetype.dev/server/internal/plugins"
)

const (
	// soundWait is how long an app waits for a plugin to hear a piece of sound before it gets the piece untouched.
	soundWait = 3 * time.Second
	// soundRush is what a plugin keeps of that wait to answer with what it has.
	soundRush = 400 * time.Millisecond
	// soundAhead is what a plugin has for a piece the player does not need yet.
	soundAhead  = 8 * time.Second
	soundRetry  = 30 * time.Second
	soundLeadMs = 5000
)

// ears is what the plugins do for it.
type ears interface {
	Hears() bool
	Listens(user string) bool
	Hear(ctx context.Context, user string, clip plugins.AudioClip, piece plugins.Piece) ([]plugins.Moment, bool)
}

type taken int

const (
	takenSound taken = iota
	// takenNothing is a piece that has no sound to hear, and never will.
	takenNothing
	// takenLater is a piece that is not there, or that the player left behind: it is tried again if the app asks.
	takenLater
)

// soundSource is where a listening gets its pieces.
type soundSource interface {
	// due says whether the player needs the piece now.
	due(seq int) bool
	take(seq int) (plugins.AudioClip, plugins.Piece, taken)
}

// listening is what the plugins of a user hear of one video: the pieces already heard, or being heard, and every
// moment to silence found so far.
type listening struct {
	ears  ears
	user  string
	src   soundSource
	mu    sync.Mutex
	heard map[int]*piece
	last  <-chan struct{}
	mute  []aac.Span
}

// piece is one piece of sound: done closes when it was heard, now when the app has waited for it long enough, and
// again is when to try one that was not.
type piece struct {
	done  chan struct{}
	again time.Time
	asked sync.Once
	now   chan struct{}
}

// listen has a piece heard once, whoever asks, and returns it. Pieces are heard one after the other, so that the one
// the player waits for has the service for itself.
func (l *listening) listen(seq int) *piece {
	l.mu.Lock()
	defer l.mu.Unlock()
	if p := l.heard[seq]; p != nil && (p.again.IsZero() || time.Now().Before(p.again)) {
		return p
	}
	p, before := &piece{done: make(chan struct{}), now: make(chan struct{})}, l.last
	l.heard[seq], l.last = p, p.done
	go func() {
		defer close(p.done)
		if before != nil && !l.src.due(seq) {
			<-before
		}
		if wait, ok := l.hear(seq, p.now); !ok {
			l.mu.Lock()
			p.again = time.Now().Add(wait)
			l.mu.Unlock()
		}
	}()
	return p
}

// hear says whether the piece was heard, or how long to wait before it is tried again if the app still wants it.
func (l *listening) hear(seq int, now <-chan struct{}) (again time.Duration, ok bool) {
	clip, sound, got := l.src.take(seq)
	if got != takenSound {
		return 0, got == takenNothing
	}
	limit := soundAhead
	if clip.Waiting {
		limit = soundWait
	}
	sound.Now = now
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	mute, ok := l.ears.Hear(ctx, l.user, clip, sound)
	l.mu.Lock()
	for _, m := range mute {
		l.mute = append(l.mute, aac.Span{StartMs: m.StartMs, EndMs: m.EndMs})
	}
	l.mu.Unlock()
	return soundRetry, ok
}

// spans returns what to silence between two times, once the piece was heard or the app waited for it long enough.
func (l *listening) spans(ctx context.Context, seq int, startMs, endMs int64) []aac.Span {
	p := l.listen(seq)
	p.asked.Do(func() { time.AfterFunc(soundWait-soundRush, func() { close(p.now) }) })
	wait := time.NewTimer(soundWait)
	defer wait.Stop()
	select {
	case <-p.done:
	case <-wait.C:
	case <-ctx.Done():
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []aac.Span
	for _, m := range l.mute {
		if m.StartMs < endMs && m.EndMs > startMs {
			out = append(out, m)
		}
	}
	return out
}
