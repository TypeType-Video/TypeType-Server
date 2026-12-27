package recommender

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type shortsService struct {
	answer func(http.ResponseWriter, *http.Request)
	better atomic.Bool
	asked  atomic.Int64
}

func shortsAgainst(t *testing.T, sv *shortsService) (*Shorts, *Metrics) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sv.asked.Add(1)
		if r.URL.Path != "/v1/shorts/next" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		if sv.better.Load() {
			io.WriteString(w, `{"videos":[]}`)
			return
		}
		sv.answer(w, r)
	}))
	t.Cleanup(srv.Close)
	cfg, m := testConfig(srv.URL), &Metrics{}
	cfg.ShortsTimeout = 100 * time.Millisecond
	return NewShorts(NewClient(cfg, http.DefaultClient), m, slog.New(slog.NewTextHandler(io.Discard, nil))), m
}

func says(code int, body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		io.WriteString(w, body)
	}
}

func TestShortsAreChosenByTheService(t *testing.T) {
	s, m := shortsAgainst(t, &shortsService{answer: says(200, `{"videos":[{"url":"a","reason":{"kind":"taste"}}],"subjects":["wood"],"channels":[]}`)})
	got, ok := s.Next(t.Context(), ShortsRequest{})
	if !ok || len(got.Videos) != 1 || got.Videos[0].URL != "a" || got.Subjects[0] != "wood" {
		t.Fatalf("got %v %+v", ok, got)
	}
	if m.ShortsPages.Load() != 1 || m.ShortsFallbacks.Load() != 0 {
		t.Errorf("counted %d pages and %d fallbacks", m.ShortsPages.Load(), m.ShortsFallbacks.Load())
	}
}

func TestAServiceThatFailsIsLeftAloneThenTriedOnce(t *testing.T) {
	for name, answer := range map[string]func(http.ResponseWriter, *http.Request){
		"error":   says(500, "no"),
		"invalid": says(422, `{"detail":"no"}`),
		"absurd":  says(200, `<html>`),
		"slow": func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			sv := &shortsService{answer: answer}
			s, m := shortsAgainst(t, sv)
			for i := range shortsFailures {
				if s.Resting(time.Now()) {
					t.Fatalf("left alone after %d failures", i)
				}
				started := time.Now()
				if _, ok := s.Next(t.Context(), ShortsRequest{}); ok {
					t.Fatal("a failure is not a choice")
				}
				if took := time.Since(started); took > time.Second {
					t.Errorf("waited %v", took)
				}
			}
			if !s.Resting(time.Now()) || m.ShortsFallbacks.Load() != shortsFailures {
				t.Errorf("should rest after %d fallbacks", m.ShortsFallbacks.Load())
			}
			later := time.Now().Add(shortsRest + time.Second)
			if s.Resting(later) || !s.Resting(later) {
				t.Error("one request alone should find out how it is")
			}
			sv.better.Store(true)
			if _, ok := s.Next(t.Context(), ShortsRequest{}); !ok || s.Resting(time.Now()) {
				t.Error("a service that answers again should be back at once")
			}
		})
	}
}

func TestAServiceWithoutShortsIsNotAskedAtEveryPage(t *testing.T) {
	sv := &shortsService{answer: says(404, `{"detail":"Not Found"}`)}
	s, _ := shortsAgainst(t, sv)
	s.Next(t.Context(), ShortsRequest{})
	if !s.Resting(time.Now().Add(shortsRest + time.Second)) {
		t.Error("an old service should be left alone for longer than a failing one")
	}
	if s.Resting(time.Now().Add(shortsUnknown + time.Second)) {
		t.Error("it may have been updated since")
	}
	if n := sv.asked.Load(); n != 1 {
		t.Errorf("asked %d times", n)
	}
}

func TestSomeoneWhoLeavesSaysNothingOfTheService(t *testing.T) {
	s, m := shortsAgainst(t, &shortsService{answer: says(500, "")})
	for range shortsFailures - 1 {
		s.Next(t.Context(), ShortsRequest{})
	}
	gone, leave := context.WithCancel(t.Context())
	leave()
	for range 5 {
		s.Next(gone, ShortsRequest{})
	}
	if s.Resting(time.Now()) || m.ShortsFallbacks.Load() != shortsFailures-1 {
		t.Error("leaving is not a failure of the service")
	}
	s.Next(t.Context(), ShortsRequest{})
	if !s.Resting(time.Now()) {
		t.Error("leaving does not excuse the failures before it either")
	}
}

func TestOneHiccupCountsOnceHoweverManyWait(t *testing.T) {
	s, m := shortsAgainst(t, &shortsService{answer: func(http.ResponseWriter, *http.Request) { time.Sleep(300 * time.Millisecond) }})
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() { s.Next(t.Context(), ShortsRequest{}) })
	}
	all.Wait()
	if s.Resting(time.Now()) || m.ShortsFallbacks.Load() != 10 {
		t.Errorf("resting after one hiccup of %d requests", m.ShortsFallbacks.Load())
	}
}
