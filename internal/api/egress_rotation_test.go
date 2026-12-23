package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeGluetun struct {
	mu    sync.Mutex
	calls []string
	known map[string]bool
	down  bool
}

func (g *fakeGluetun) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Header.Get("X-API-Key") != "k" {
		w.WriteHeader(401)
		return
	}
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, `{"status":"running"}`)
		return
	}
	g.calls = append(g.calls, r.URL.Path+" "+string(b))
	if strings.Contains(string(b), `"names"`) {
		for n := range g.known {
			if strings.Contains(string(b), `"`+n+`"`) {
				return
			}
		}
		w.WriteHeader(400)
	}
}

func testRotation(t *testing.T, servers []string, known map[string]bool, accept func(string) exitVerdict) (*egressRotation, *fakeGluetun) {
	g := &fakeGluetun{known: known}
	srv := httptest.NewServer(http.HandlerFunc(g.handler))
	t.Cleanup(srv.Close)
	e := &egressRotation{s: &Server{Log: slog.New(slog.DiscardHandler)}, url: srv.URL, key: "k", servers: servers,
		refused: map[string]time.Time{}, unknown: map[string]bool{}, forget: func() {}}
	e.accept = func(_ context.Context, _ string) exitVerdict { return accept(e.current) }
	e.reaches = func(context.Context) bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return !g.down
	}
	e.brisk = func(context.Context) bool { return true }
	return e, g
}

func TestRotationSkipsUnknownAndKeepsAccepted(t *testing.T) {
	e, g := testRotation(t, []string{"gone"}, map[string]bool{}, func(string) exitVerdict { return exitAccepted })
	if !e.rotate(context.Background(), "test", "v") || !e.unknown["gone"] || e.current != "" || len(g.calls) != 3 {
		t.Fatalf("current %q unknown %v calls %v", e.current, e.unknown, g.calls)
	}
	if e.rotate(context.Background(), "again", "v") {
		t.Fatal("rotated twice within ten minutes")
	}
}

func TestRotationReturnsToLastAccepted(t *testing.T) {
	e, g := testRotation(t, []string{"a", "b", "c"}, map[string]bool{"a": true, "b": true, "c": true}, func(string) exitVerdict { return exitOnHold })
	e.accepted, e.current = "a", "c"
	if e.rotate(context.Background(), "test", "v") {
		t.Fatal("no exit accepted")
	}
	if e.current != "a" || !strings.Contains(g.calls[len(g.calls)-1], `"a"`) {
		t.Fatalf("did not go back: %q %v", e.current, g.calls)
	}
}

func TestRotationRandomReconnectWithoutNames(t *testing.T) {
	e, g := testRotation(t, nil, nil, func(string) exitVerdict { return exitAccepted })
	if !e.rotate(context.Background(), "test", "v") || len(g.calls) != 2 || !strings.Contains(g.calls[0], "stopped") {
		t.Fatalf("calls %v", g.calls)
	}
}

func TestRotationStopsWhenTunnelStaysDown(t *testing.T) {
	e, g := testRotation(t, nil, nil, func(string) exitVerdict { return exitAccepted })
	g.down = true
	if e.rotate(context.Background(), "test", "v") || len(g.calls) != 2 {
		t.Fatalf("restarted a tunnel that never came back: %v", g.calls)
	}
}

func TestRotationWaitsForTheTunnel(t *testing.T) {
	e, g := testRotation(t, nil, nil, func(string) exitVerdict { return exitAccepted })
	g.down = true
	e.wait, e.poll = time.Second, 10*time.Millisecond
	go func() {
		time.Sleep(100 * time.Millisecond)
		g.mu.Lock()
		g.down = false
		g.mu.Unlock()
	}()
	if !e.rotate(context.Background(), "test", "v") || len(g.calls) != 2 {
		t.Fatalf("calls %v", g.calls)
	}
}

func TestRotationTriesAgainSoonWhenNoExitPassed(t *testing.T) {
	e, _ := testRotation(t, nil, nil, func(string) exitVerdict { return exitOnHold })
	e.rotate(context.Background(), "test", "v")
	if rest := time.Until(e.restUntil); rest <= 0 || rest > refusedRest {
		t.Fatalf("next try in %v", rest)
	}
	e.restUntil, e.accept = time.Time{}, func(context.Context, string) exitVerdict { return exitAccepted }
	e.rotate(context.Background(), "test", "v")
	if rest := time.Until(e.restUntil); rest < rotationRest-time.Minute {
		t.Fatalf("a working exit is kept only %v", rest)
	}
}

func TestDeadExitsAreNoAttempt(t *testing.T) {
	names, known := []string{"a", "b", "c", "d", "e", "f"}, map[string]bool{}
	for _, n := range names {
		known[n] = true
	}
	tried := 0
	e, _ := testRotation(t, names, known, func(string) exitVerdict {
		if tried++; tried < len(names) {
			return exitDead
		}
		return exitAccepted
	})
	if !e.rotate(context.Background(), "test", "v") || tried != len(names) {
		t.Fatalf("stopped after %d exits, the last one works", tried)
	}
}

func TestRotationStaysOffTheExitsThatRefuseThePlayer(t *testing.T) {
	known := map[string]bool{"a": true, "b": true, "c": true, "d": true}
	e, _ := testRotation(t, []string{"a", "b", "c", "d"}, known, func(n string) exitVerdict {
		if n == "c" {
			return exitOnHold
		}
		return exitDead
	})
	e.accepted, e.current = "a", "d"
	if e.rotate(context.Background(), "test", "v") || e.current != "c" {
		t.Fatalf("ended on %q, want the only exit whose player answers", e.current)
	}
}

func TestCutCallsWaitForTheMove(t *testing.T) {
	e, g := testRotation(t, nil, nil, func(string) exitVerdict { return exitAccepted })
	e.settled(t.Context())
	g.down = true
	e.wait, e.poll = 2*time.Second, 5*time.Millisecond
	moved := make(chan struct{})
	go func() { e.move(context.Background(), ""); close(moved) }()
	for range 1000 {
		if e.moving.Load() != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	waited := make(chan struct{})
	go func() { e.settled(context.Background()); close(waited) }()
	select {
	case <-waited:
		t.Fatal("sent again into a closed tunnel")
	case <-time.After(50 * time.Millisecond):
	}
	g.mu.Lock()
	g.down = false
	g.mu.Unlock()
	<-moved
	<-waited
}
