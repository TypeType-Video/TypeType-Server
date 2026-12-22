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

func TestShortMemoryNeverStopsAPlayingSession(t *testing.T) {
	st := NewStore(Options{Idle: 4 * time.Minute, BudgetBytes: 10 << 20})
	playing := heldSession(st, "playing", 10*time.Second, 40<<20)
	prepared := preparedSession(st, "hover", "u|h", 3*time.Second, 3*time.Second)
	prepared.bytes = 10 << 20
	st.sweepOnce()
	if playing.asleep || !prepared.asleep {
		t.Fatalf("asleep: playing %v, prepared %v", playing.asleep, prepared.asleep)
	}
}

func TestShortMemorySparesPreparedSessionsWhileOthersCanSleep(t *testing.T) {
	st := NewStore(Options{Idle: 4 * time.Minute, BudgetBytes: 30 << 20})
	prepared := preparedSession(st, "hover", "u|h", 50*time.Second, 50*time.Second)
	prepared.bytes = 5 << 20
	left := heldSession(st, "left", 35*time.Second, 20<<20)
	playing := heldSession(st, "playing", 5*time.Second, 20<<20)
	st.sweepOnce()
	if !left.asleep || prepared.asleep || playing.asleep {
		t.Fatalf("asleep: left %v, prepared %v, playing %v", left.asleep, prepared.asleep, playing.asleep)
	}
}

func TestASessionIsForgottenAfterHours(t *testing.T) {
	st := NewStore(Options{Idle: 4 * time.Minute})
	heldSession(st, "left", forgetAfter+time.Minute, 0)
	heldSession(st, "paused", forgetAfter-time.Minute, 0)
	st.sweepOnce()
	if st.Lookup("left") != nil || st.Lookup("paused") == nil {
		t.Fatal("only the session silent for too long should go")
	}
}

func TestTheOldestSessionsGoWhenTheirRecordsFillTheMemory(t *testing.T) {
	st := NewStore(Options{Idle: forgetAfter})
	for i := range 5 {
		s := heldSession(st, "s"+strconv.Itoa(i), time.Duration(5-i)*time.Hour, 0)
		s.tracks[audioTrack].init = make([]byte, recordBudget/4)
	}
	st.sweepOnce()
	if st.Lookup("s0") != nil || st.Lookup("s1") != nil || st.Lookup("s2") == nil || st.Lookup("s4") == nil {
		t.Fatal("the sessions silent for longest should go first, and no more than needed")
	}
}

func TestAReplacedSessionAnswersUntilItsClientLeftIt(t *testing.T) {
	st := NewStore(Options{Idle: 4 * time.Minute})
	switching := heldSession(st, "switching", time.Second, 0)
	left := heldSession(st, "left", playingWithin+time.Second, 0)
	st.Replace(switching)
	st.Replace(left)
	if st.Lookup("switching") == nil {
		t.Fatal("a late request would find no session")
	}
	st.sweepOnce()
	if st.Lookup("switching") == nil || st.Lookup("left") != nil {
		t.Fatal("a replaced session should go once its client stopped asking it")
	}
}

func TestAFailedSessionDoesNotStayForHours(t *testing.T) {
	st := NewStore(Options{Idle: 4 * time.Minute})
	heldSession(st, "failed", 5*time.Minute, 10<<20).failKind = FailUpstreamRefused
	heldSession(st, "failing", time.Minute, 10<<20).failKind = FailUpstreamRefused
	st.sweepOnce()
	if st.Lookup("failed") != nil || st.Lookup("failing") == nil {
		t.Fatal("a failed session should only stay while its client may still read the failure")
	}
}
