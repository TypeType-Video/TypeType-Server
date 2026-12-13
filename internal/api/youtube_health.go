package api

import (
	"sync"
	"time"
)

type youtubeState string

const (
	youtubeOK         youtubeState = "ok"
	youtubeRecovering youtubeState = "recovering"
	youtubeBlocked    youtubeState = "blocked"
)

// suspicionRest spaces the checks a refused player starts while the last video played still plays.
const suspicionRest = 30 * time.Second

// youtubeHealth is what viewers are told about YouTube: it answers, it refuses this server while a repair runs, or
// it refuses it and nothing more can be tried for now.
type youtubeHealth struct {
	mu         sync.Mutex
	state      youtubeState
	acceptedAt time.Time
	refused    map[string]struct{}
	changed    func(youtubeState)
}

func newYoutubeHealth(changed func(youtubeState)) *youtubeHealth {
	return &youtubeHealth{state: youtubeOK, refused: map[string]struct{}{}, changed: changed}
}

func (h *youtubeHealth) set(state youtubeState) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if state == youtubeOK {
		h.acceptedAt = time.Now()
	} else {
		h.acceptedAt = time.Time{}
	}
	if state != youtubeRecovering {
		clear(h.refused)
	}
	if h.state == state {
		return
	}
	h.state = state
	if h.changed != nil {
		h.changed(state)
	}
}

func (h *youtubeHealth) get() youtubeState {
	if h == nil {
		return youtubeOK
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state
}

func (h *youtubeHealth) trusted() bool {
	if h == nil {
		return true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.state == youtubeOK && time.Since(h.acceptedAt) < suspicionRest
}

func (h *youtubeHealth) refuse(videoID string) {
	h.mu.Lock()
	h.refused[videoID] = struct{}{}
	h.mu.Unlock()
}

func (h *youtubeHealth) wasRefused(videoID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.refused[videoID]
	return ok
}
