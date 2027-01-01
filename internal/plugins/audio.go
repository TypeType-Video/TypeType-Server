package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"typetype.dev/server/internal/captions"
)

const (
	maxMoments      = 200
	momentOverlapMs = 2000
	// audioMargin is what a plugin keeps of its time to answer once the services it asked had to.
	audioMargin = 200 * time.Millisecond
	// audioNeeds is what a piece waiting for its turn keeps of its time to be heard.
	audioNeeds  = time.Second
	deafAfter   = 3
	deafBase    = time.Minute
	deafMax     = 8 * time.Minute
	audioAtOnce = 2
)

// AudioClip is a piece of the sound of a video a user plays. The sound itself, an AAC stream in ADTS that decodes on
// its own, stays with the server: a form field with sound true sends it to a local address. It starts LeadMs before
// StartMs, with sound the plugin already had, so a word cut between two pieces is heard whole. Times are on the
// video's clock. Waiting says the player needs this piece now.
type AudioClip struct {
	VideoURL   string `json:"videoUrl"`
	Piece      int    `json:"piece"`
	StartMs    int64  `json:"startMs"`
	EndMs      int64  `json:"endMs"`
	LeadMs     int64  `json:"leadMs"`
	Language   string `json:"language,omitempty"`
	Waiting    bool   `json:"waiting"`
	DeadlineMs int64  `json:"deadlineMs"`
}

type AudioRequest struct {
	Account AccountRef `json:"account"`
	Clip    AudioClip  `json:"clip"`
}

// AudioAnswer lists what the server silences for this user. An answer after the deadline is lost.
type AudioAnswer struct {
	Mute []Moment `json:"mute"`
}

// Moment is a stretch of the video, in milliseconds.
type Moment struct {
	StartMs int64 `json:"startMs"`
	EndMs   int64 `json:"endMs"`
}

// Piece is the sound of a clip, an ADTS stream, and what reads the captions of its video: it waits for them until
// ctx ends, and is nil when nothing can. Now closes when the player is about to go on without an answer: what the
// plugin waits for ends there, so it can still answer with what it has.
type Piece struct {
	Sound    []byte
	Captions func(ctx context.Context) (captions.Track, bool)
	Now      <-chan struct{}
}

func (c AudioClip) check(raw json.RawMessage) ([]Moment, error) {
	var a AudioAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	if len(a.Mute) > maxMoments {
		return nil, fmt.Errorf("mute: more than %d moments", maxMoments)
	}
	for i, m := range a.Mute {
		if m.StartMs >= m.EndMs || m.StartMs < c.StartMs-c.LeadMs-momentOverlapMs || m.EndMs > c.EndMs+momentOverlapMs {
			return nil, fmt.Errorf("mute[%d]: %d to %d is not inside the clip", i, m.StartMs, m.EndMs)
		}
	}
	return a.Mute, nil
}

// pause stops giving sound to a plugin whose service keeps failing, so each piece of a video does not wait for it:
// a minute after three failures in a row, then twice as long each time.
type pause struct {
	mu     sync.Mutex
	failed int
	until  time.Time
	wait   time.Duration
}

func (p *pause) open(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !now.Before(p.until)
}

func (p *pause) note(now time.Time, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ok {
		p.failed, p.wait = 0, 0
		return
	}
	if p.failed++; p.failed >= deafAfter {
		p.wait = min(max(2*p.wait, deafBase), deafMax)
		p.until = now.Add(p.wait)
	}
}

// Hears says whether any plugin in service hears what its users play.
func (m *Manager) Hears() bool {
	if m == nil || !m.on.Load() {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.byID {
		if p.Policy().Grants(PermAudio) {
			return true
		}
	}
	return false
}

// Listens says whether user turned on a plugin that hears what they play.
func (m *Manager) Listens(user string) bool {
	if m == nil || user == "" || !m.on.Load() {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id, p := range m.byID {
		if p.Policy().Grants(PermAudio) && m.links.allows(id, user, PermAudio) {
			return true
		}
	}
	return false
}

// Hear gives a piece of sound to every plugin that hears what user plays and returns what they want silenced. ctx has
// the deadline. ok is false when one of them had no answer in time.
func (m *Manager) Hear(ctx context.Context, user string, clip AudioClip, piece Piece) (mute []Moment, ok bool) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	ok = true
	for _, p := range m.Active() {
		id := p.Ref().ID
		if !p.Policy().Grants(PermAudio) || !m.links.allows(id, user, PermAudio) {
			continue
		}
		wg.Go(func() {
			got, err := m.sessions.get(sessKey{plugin: id, user: user}).hear(ctx, p, clip, piece)
			mu.Lock()
			defer mu.Unlock()
			mute, ok = append(mute, got...), ok && err == nil
		})
	}
	wg.Wait()
	return mute, ok
}

// turn takes one of the places to hear a piece, and gives up at until or when now closes.
func (p *Plugin) turn(ctx context.Context, until time.Time, now <-chan struct{}) bool {
	select {
	case p.ears <- struct{}{}:
		return true
	default:
	}
	late := time.NewTimer(time.Until(until))
	defer late.Stop()
	select {
	case p.ears <- struct{}{}:
		return true
	case <-late.C:
	case <-now:
	case <-ctx.Done():
	}
	return false
}

var errDeaf = errors.New("the plugin gets no sound now")

// errUnheard is a piece that got no place and has no captions: what the plugin remembered of it counts, and it is heard
// later if there is still time.
var errUnheard = errors.New("the piece waited too long for a place")

// hear runs beside the session's queue: a plugin busy with an event still hears the sound in time. Without a place, the
// plugin may ask nothing more, and answers with what it has.
func (s *session) hear(ctx context.Context, p *Plugin, clip AudioClip, piece Piece) ([]Moment, error) {
	s.signal()
	if !s.deaf.open(time.Now()) || !p.usage.allow(PermAudio, s.key.user, time.Now()) {
		p.usage.note(PermAudio, true)
		return nil, errDeaf
	}
	acct, ok := s.account()
	if !ok {
		return nil, errDeaf
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.ctx, cancel)()
	until, _ := ctx.Deadline()
	answerBy := until.Add(-audioMargin)
	placed := p.turn(ctx, until.Add(-audioNeeds), piece.Now)
	if placed {
		defer func() { <-p.ears }()
	} else {
		answerBy = time.Now()
	}
	p.usage.note(PermAudio, !placed)
	call := &accountCall{plugin: s.key.plugin, user: s.key.user, sess: s, piece: piece, clip: clip, answerBy: answerBy}
	clip.DeadlineMs = max(time.Until(call.answerBy).Milliseconds(), 0)
	var mute []Moment
	call.check = func(raw json.RawMessage) (err error) {
		mute, err = clip.check(raw)
		return err
	}
	_, err := p.runFor(ctx, FnAudio, call, acct, AudioRequest{Account: acct, Clip: clip})
	if s.ctx.Err() != nil {
		return nil, errDeaf
	}
	if placed {
		s.deaf.note(time.Now(), err == nil)
	}
	if err != nil {
		return nil, err
	}
	if !placed && piece.Captions == nil {
		return mute, errUnheard
	}
	return mute, nil
}
