package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestExitIsSuspectOnceEnoughCallsStayUnanswered(t *testing.T) {
	asked := make(chan struct{}, 8)
	p := &exitPace{suspect: func() { asked <- struct{}{} }}
	for range lateEnough - 1 {
		p.answered(true)
	}
	select {
	case <-asked:
		t.Fatal("suspect before enough calls were late")
	case <-time.After(20 * time.Millisecond):
	}
	p.answered(true)
	select {
	case <-asked:
	case <-time.After(time.Second):
		t.Fatal("a silent exit was never suspected")
	}
}

func TestExitThatAnswersMostCallsIsNotSuspect(t *testing.T) {
	var asked atomic.Int32
	p := &exitPace{suspect: func() { asked.Add(1) }}
	for i := range 200 {
		p.answered(i%10 == 9)
	}
	time.Sleep(20 * time.Millisecond)
	if asked.Load() != 0 {
		t.Fatal("suspect although nine calls in ten were answered")
	}
}

func probeOf(t *testing.T, h http.HandlerFunc) exitProbe {
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return exitProbe{site: srv.URL}
}

func TestProbeTellsASlowExitFromAFastOne(t *testing.T) {
	page := make([]byte, 900_000)
	fast := probeOf(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(page) })
	slow := probeOf(t, func(w http.ResponseWriter, r *http.Request) {
		for part := range slices.Chunk(page, 30_000) {
			if _, err := w.Write(part); err != nil || r.Context().Err() != nil {
				return
			}
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	})
	if !fast.brisk(t.Context()) {
		t.Fatal("a fast exit was found slow")
	}
	if slow.brisk(t.Context()) {
		t.Fatal("300 KB/s passed for a fast exit")
	}
}

func TestProbeDoesNotTimeAPageTooSmall(t *testing.T) {
	refused := probeOf(t, func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusTooManyRequests)
	})
	if !refused.brisk(t.Context()) {
		t.Fatal("a refusal passed for a slow exit")
	}
	if refused.reaches(t.Context()) {
		t.Fatal("an exit YouTube refuses passed for a working tunnel")
	}
}

func TestSlowExitIsLeftAlthoughYouTubeAcceptsIt(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}}}
	a := testAcceptance(f, "bbb")
	e, g := testRotation(t, nil, nil, func(string) exitVerdict { return exitAccepted })
	var slow atomic.Bool
	slow.Store(true)
	e.brisk = func(context.Context) bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return len(g.calls) > 0 || !slow.Load()
	}
	a.rotation = e

	a.tooSlow()
	if len(g.calls) != 2 {
		t.Fatalf("calls %v, want the tunnel restarted once", g.calls)
	}

	e.restUntil, g.calls = time.Time{}, nil
	slow.Store(false)
	a.tooSlow()
	if len(g.calls) != 0 {
		t.Fatalf("left an exit that is fast: %v", g.calls)
	}
}

func TestRotationLeavesASlowExitForTheNext(t *testing.T) {
	e, _ := testRotation(t, []string{"slow", "fast"}, map[string]bool{"slow": true, "fast": true}, func(string) exitVerdict { return exitAccepted })
	e.accepted = "slow"
	e.brisk = func(context.Context) bool { return e.current == "fast" }
	if !e.rotate(t.Context(), "test", "v") || e.current != "fast" {
		t.Fatalf("stayed on %q", e.current)
	}
}
