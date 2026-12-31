package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"typetype.dev/server/internal/config"
	"typetype.dev/server/internal/sabr"
)

func TestDisabledYoutubeChecksLeaveRecoveryToPlayback(t *testing.T) {
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("background check contacted the token service")
	}))
	defer token.Close()
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}}}
	a := testAcceptance(f, "bbb")
	a.s.Cfg = &config.Config{YoutubeChecks: false}
	a.s.Sabr = sabr.NewStore(sabr.Options{TokenURL: token.URL, Idle: time.Minute, BudgetBytes: 1 << 20})
	a.health = newYoutubeHealth(nil)

	a.watchOnce()
	a.health.set(youtubeBlocked)
	a.watchOnce()
	if !a.onHold("player_refused", refusedAt{}) {
		t.Fatal("playback could not start recovery")
	}
	waitIdle(t, a)
	if a.health.get() != youtubeOK {
		t.Fatal("playback did not recover")
	}
}

func TestAnotherExitIsTriedWhileYoutubeStillRefuses(t *testing.T) {
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"generation":"g1"}`)
	}))
	defer token.Close()
	a := testAcceptance(&fakeChecks{verdicts: []map[string]bool{{}}}, "bbb")
	a.s.Cfg = &config.Config{YoutubeChecks: true}
	a.s.Sabr = sabr.NewStore(sabr.Options{TokenURL: token.URL, Idle: time.Minute, BudgetBytes: 1 << 20})
	a.health = newYoutubeHealth(nil)
	a.health.set(youtubeBlocked)
	a.checked = "g1"
	a.rotation, _ = testRotation(t, nil, nil, func(string) exitVerdict { return exitAccepted })

	a.watchOnce()
	waitIdle(t, a)

	if state := a.health.get(); state != youtubeOK {
		t.Fatalf("youtube still %s: no other exit was tried", state)
	}
}
