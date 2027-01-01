package api

import (
	"bytes"
	"context"
	"net/http"
	"sync"

	"typetype.dev/server/internal/aac"
	"typetype.dev/server/internal/plugins"
	"typetype.dev/server/internal/sabr"
)

const (
	soundBehindMs  = 1000
	soundStartupMs = 500
)

// sounds follows the sessions whose user has a plugin that hears what they play.
type sounds struct {
	ears  ears
	store *sabr.Store
	who   func(*http.Request) string
	read  trackOf
	mu    sync.Mutex
	byID  map[string]*hearing
}

// hearing is one such session.
type hearing struct {
	listening
	ss    *sabr.Session
	track aac.Track
	read  trackOf
	said  said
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
	h = &hearing{listening: listening{ears: l.ears, user: user, heard: map[int]*piece{}}, ss: ss, read: l.read}
	h.src = h
	l.byID[ss.ID] = h
	l.mu.Unlock()
	for _, seq := range ss.SoundAhead() {
		h.listen(seq)
	}
	return h
}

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

func (h *hearing) take(seq int) (clip plugins.AudioClip, sound plugins.Piece, got taken) {
	init, seg, before := h.ss.Sound(seq)
	if seg == nil {
		return clip, sound, takenLater
	}
	defer seg.Release()
	var lead []byte
	if before != nil {
		defer before.Release()
		lead = before.Data()
	}
	track, ok := aac.NewTrack(init)
	if !ok {
		return clip, sound, takenNothing
	}
	at := h.ss.PlayerMs()
	if seg.EndMs() < at-soundBehindMs {
		return clip, sound, takenLater
	}
	clip = plugins.AudioClip{VideoURL: "https://www.youtube.com/watch?v=" + h.ss.VideoID, Piece: seq, StartMs: seg.StartMs,
		EndMs: seg.EndMs(), Language: soundLanguage(h.ss.Audio), Waiting: at >= seg.StartMs-soundStartupMs}
	stream, from := track.ADTS(nil, lead, seg.StartMs-soundLeadMs)
	if len(stream) > 0 {
		clip.LeadMs = max(seg.StartMs-from, 0)
	}
	if stream, _ = track.ADTS(stream, seg.Data(), 0); stream == nil {
		return clip, sound, takenNothing
	}
	h.mu.Lock()
	h.track = track
	h.mu.Unlock()
	return clip, plugins.Piece{Sound: stream, Captions: h.captions}, takenSound
}

// quiet returns the bytes of a piece with what the plugins want silenced, waiting for them at most soundWait. The
// segment itself stays as YouTube sent it: another reader, or the same one without the plugin, hears all of it.
func (h *hearing) quiet(ctx context.Context, seg *sabr.Segment) []byte {
	spans := h.spans(ctx, seg.Seq, seg.StartMs, seg.EndMs())
	if len(spans) == 0 {
		return seg.Data()
	}
	h.mu.Lock()
	track := h.track
	h.mu.Unlock()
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
