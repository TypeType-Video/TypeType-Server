package api

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"time"

	"typetype.dev/server/internal/aac"
	"typetype.dev/server/internal/plugins"
	"typetype.dev/server/internal/sabr"
)

const (
	// soundWait is how long an app waits for a plugin to hear a piece of sound before it gets the piece untouched.
	soundWait = 3 * time.Second
	// soundRush is what a plugin keeps of that wait to answer with what it has.
	soundRush = 400 * time.Millisecond
	// soundAhead is what a plugin has for a piece the player does not need yet.
	soundAhead     = 8 * time.Second
	soundRetry     = 30 * time.Second
	soundLeadMs    = 5000
	soundBehindMs  = 1000
	soundStartupMs = 500
)

// ears is what the plugins do for it.
type ears interface {
	Hears() bool
	Listens(user string) bool
	Hear(ctx context.Context, user string, clip plugins.AudioClip, piece plugins.Piece) ([]plugins.Moment, bool)
}

// sounds follows the sessions whose user has a plugin that hears what they play.
type sounds struct {
	ears  ears
	store *sabr.Store
	who   func(*http.Request) string
	read  trackOf
	mu    sync.Mutex
	byID  map[string]*hearing
}

// hearing is one such session: the pieces already heard, or being heard, and every moment to silence found so far.
type hearing struct {
	ears  ears
	user  string
	ss    *sabr.Session
	mu    sync.Mutex
	heard map[int]*piece
	last  <-chan struct{}
	mute  []aac.Span
	track aac.Track
	read  trackOf
	said  said
}

// piece is one piece of sound: done closes when it was heard, now when the app has waited for it long enough, and
// again is when to try one that was not.
type piece struct {
	done  chan struct{}
	again time.Time
	asked sync.Once
	now   chan struct{}
}

func newSounds(store *sabr.Store, e ears, who func(*http.Request) string, read trackOf) *sounds {
	l := &sounds{ears: e, store: store, who: who, read: read, byID: map[string]*hearing{}}
	store.SetOnSound(func(ss *sabr.Session, seq int) {
		l.mu.Lock()
		h := l.byID[ss.ID]
		l.mu.Unlock()
		if h != nil {
			h.listen(seq)
		}
	})
	return l
}

// of returns the hearing of a session, nil when nobody hears it, and starts on the sound already there the first
// time: each later piece is heard as soon as it is whole, before the app asks for it. The TV app opens its sessions
// without the account, to share what the server prepared, so the request tells whose session it is.
func (l *sounds) of(r *http.Request, ss *sabr.Session) *hearing {
	if l == nil || !l.ears.Hears() || !ss.PlainSound() {
		return nil
	}
	l.mu.Lock()
	h := l.byID[ss.ID]
	l.mu.Unlock()
	if h != nil {
		if !l.ears.Listens(h.user) {
			return nil
		}
		return h
	}
	user := ss.UserID
	if !l.ears.Listens(user) {
		if user = l.who(r); !l.ears.Listens(user) {
			return nil
		}
	}
	l.mu.Lock()
	if h = l.byID[ss.ID]; h != nil {
		l.mu.Unlock()
		return h
	}
	for id := range l.byID {
		if l.store.Lookup(id) == nil {
			delete(l.byID, id)
		}
	}
	h = &hearing{ears: l.ears, user: user, ss: ss, heard: map[int]*piece{}, read: l.read}
	l.byID[ss.ID] = h
	l.mu.Unlock()
	for _, seq := range ss.SoundAhead() {
		h.listen(seq)
	}
	return h
}

// listen has a piece heard once, whoever asks, and returns it. Pieces are heard one after the other, so that the one the player waits for has the service for itself.
func (h *hearing) listen(seq int) *piece {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p := h.heard[seq]; p != nil && (p.again.IsZero() || time.Now().Before(p.again)) {
		return p
	}
	p, before := &piece{done: make(chan struct{}), now: make(chan struct{})}, h.last
	h.heard[seq], h.last = p, p.done
	go func() {
		defer close(p.done)
		if before != nil && !h.due(seq) {
			<-before
		}
		if wait, ok := h.hear(seq, p.now); !ok {
			h.mu.Lock()
			p.again = time.Now().Add(wait)
			h.mu.Unlock()
		}
	}()
	return p
}

// due says whether the player needs the piece now.
func (h *hearing) due(seq int) bool {
	_, seg, before := h.ss.Sound(seq)
	if before != nil {
		before.Release()
	}
	if seg == nil {
		return false
	}
	defer seg.Release()
	return h.ss.PlayerMs() >= seg.StartMs-soundStartupMs
}

// hear says whether the piece was heard, or how long to wait before it is tried again if the app still wants it.
func (h *hearing) hear(seq int, now <-chan struct{}) (again time.Duration, ok bool) {
	init, seg, before := h.ss.Sound(seq)
	if seg == nil {
		return 0, false
	}
	defer seg.Release()
	var lead []byte
	if before != nil {
		defer before.Release()
		lead = before.Data()
	}
	track, ok := aac.NewTrack(init)
	if !ok {
		return 0, true
	}
	at := h.ss.PlayerMs()
	if seg.EndMs() < at-soundBehindMs {
		return 0, false
	}
	clip := plugins.AudioClip{VideoURL: "https://www.youtube.com/watch?v=" + h.ss.VideoID, Piece: seq, StartMs: seg.StartMs,
		EndMs: seg.EndMs(), Language: soundLanguage(h.ss.Audio), Waiting: at >= seg.StartMs-soundStartupMs}
	sound, from := track.ADTS(nil, lead, seg.StartMs-soundLeadMs)
	if len(sound) > 0 {
		clip.LeadMs = max(seg.StartMs-from, 0)
	}
	if sound, _ = track.ADTS(sound, seg.Data(), 0); sound == nil {
		return 0, true
	}
	limit := soundAhead
	if clip.Waiting {
		limit = soundWait
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	mute, ok := h.ears.Hear(ctx, h.user, clip, plugins.Piece{Sound: sound, Captions: h.captions, Now: now})
	h.mu.Lock()
	h.track = track
	for _, m := range mute {
		h.mute = append(h.mute, aac.Span{StartMs: m.StartMs, EndMs: m.EndMs})
	}
	h.mu.Unlock()
	return soundRetry, ok
}

// quiet returns the bytes of a piece with what the plugins want silenced, waiting for them at most soundWait. The
// segment itself stays as YouTube sent it: another reader, or the same one without the plugin, hears all of it.
func (h *hearing) quiet(ctx context.Context, seg *sabr.Segment) []byte {
	p := h.listen(seg.Seq)
	p.asked.Do(func() { time.AfterFunc(soundWait-soundRush, func() { close(p.now) }) })
	wait := time.NewTimer(soundWait)
	defer wait.Stop()
	select {
	case <-p.done:
	case <-wait.C:
	case <-ctx.Done():
	}
	var spans []aac.Span
	h.mu.Lock()
	track := h.track
	for _, m := range h.mute {
		if m.StartMs < seg.EndMs() && m.EndMs > seg.StartMs {
			spans = append(spans, m)
		}
	}
	h.mu.Unlock()
	if len(spans) == 0 {
		return seg.Data()
	}
	data := bytes.Clone(seg.Data())
	track.Mute(data, spans)
	return data
}

// soundLanguage is the language of a dubbed video's track, as in "fr-FR.4"; most videos do not say.
func soundLanguage(f *sabr.Format) string {
	id := f.AudioTrackID()
	if id == nil {
		return ""
	}
	for i, c := range *id {
		if c == '-' || c == '.' {
			return (*id)[:i]
		}
	}
	return *id
}
