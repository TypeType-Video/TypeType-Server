package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"typetype.dev/server/internal/sabr"
)

func TestAnotherExitIsTriedWhileYoutubeStillRefuses(t *testing.T) {
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"generation":"g1"}`)
	}))
	defer token.Close()
	a := testAcceptance(&fakeChecks{verdicts: []map[string]bool{{}}}, "bbb")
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
