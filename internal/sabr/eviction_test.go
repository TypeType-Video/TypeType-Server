package sabr

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func heldSession(st *Store, id string, silent time.Duration, held int64) *Session {
	_, cancel := context.WithCancel(context.Background())
	s := &Session{ID: id, store: st, cancel: cancel, changed: make(chan struct{}), lastUsed: time.Now().Add(-silent), bytes: held}
	s.tracks[videoTrack], s.tracks[audioTrack] = newTrack(&Format{Itag: 248}), newTrack(&Format{Itag: 251})
	st.sessions[s.ID] = s
	return s
}

func TestNoNumberOfSessionsEndsAPausedOne(t *testing.T) {
	st := NewStore(Options{Idle: 4 * time.Minute, BudgetBytes: 512 << 20})
	heldSession(st, "paused", 3*time.Minute, 10<<20)
	for i := range 500 {
		heldSession(st, "other-"+strconv.Itoa(i), time.Duration(i%25)*time.Second, 14<<20)
	}
	st.sweepOnce()
	if s := st.Lookup("paused"); s == nil || !s.asleep {
		t.Fatal("the paused session should sleep, not go")
	}
}

func TestShortMemoryPutsTheLongestSilentToSleepFirst(t *testing.T) {
	st := NewStore(Options{Idle: 4 * time.Minute, BudgetBytes: 30 << 20})
	older := heldSession(st, "older", 2*time.Minute, 10<<20)
	recent := heldSession(st, "recent", time.Minute, 10<<20)
	playing := heldSession(st, "playing", 5*time.Second, 20<<20)
	st.sweepOnce()
	if !older.asleep || recent.asleep || playing.asleep {
		t.Fatalf("asleep: older %v, recent %v, playing %v", older.asleep, recent.asleep, playing.asleep)
	}
}
