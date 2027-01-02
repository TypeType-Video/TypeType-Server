package recommender

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"typetype.dev/server/internal/youtube"
)

func TestAPageCountsOnceHoweverOftenItIsOpened(t *testing.T) {
	p := NewPageStore(newMemCache(), testConfig("x"))
	ctx := context.Background()
	p.Saw(ctx, "u", 1, []string{"a", "b"})
	p.Saw(ctx, "u", 1, []string{"a", "b"})
	p.Saw(ctx, "u", 2, []string{"b"})
	got := p.Shown(ctx, "u")
	if len(got) != 2 || got[0] != (ShownVideo{"a", 1, 1}) || got[1] != (ShownVideo{"b", 2, 0}) {
		t.Fatalf("shown %v", got)
	}
	if other := p.Shown(ctx, "someone"); len(other) != 0 {
		t.Fatalf("someone else was shown %v", other)
	}
	p.Saw(ctx, "gone", 1, []string{"a"})
	p.ForgetShown(ctx, "gone")
	if gone := p.Shown(ctx, "gone"); len(gone) != 0 {
		t.Fatalf("still kept %v", gone)
	}
	p.now = func() time.Time { return time.Now().Add(shownTTL + time.Hour) }
	if old := p.Shown(ctx, "u"); len(old) != 0 {
		t.Fatalf("kept past its time: %v", old)
	}
}

func TestShownKeepsTheNewest(t *testing.T) {
	p := NewPageStore(newMemCache(), testConfig("x"))
	at := time.Now()
	for page := range 30 {
		p.now = func() time.Time { return at.Add(time.Duration(page) * time.Minute) }
		var urls []string
		for i := range 40 {
			urls = append(urls, strconv.Itoa(page*40+i))
		}
		p.Saw(context.Background(), "u", int64(page+1), urls)
	}
	kept := map[string]bool{}
	for _, v := range p.Shown(context.Background(), "u") {
		kept[v.URL] = true
	}
	if len(kept) != maxShown || kept["0"] || !kept["1199"] {
		t.Fatalf("%d kept, oldest %t, newest %t", len(kept), kept["0"], kept["1199"])
	}
}

func TestResumedVideosAreNotCounted(t *testing.T) {
	page := &Page{Rows: []Row{{ID: "continue", VideoURLs: []string{"a"}}, {ID: "discovery", VideoURLs: []string{"b"}}}}
	if got := proposed(page, []youtube.VideoItem{{URL: "a"}, {URL: "b"}}); len(got) != 1 || got[0] != "b" {
		t.Fatalf("counted %v", got)
	}
}

func TestTheRecommenderIsToldWhatTheHomeShowed(t *testing.T) {
	sent := make(chan []any, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == "/v1/plan" {
			shown, _ := body["shown"].([]any)
			sent <- shown
			json.NewEncoder(w).Encode(map[string]any{"plan_id": "p", "sources": []any{map[string]any{"kind": "search", "query": "q"}}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"rows": []any{map[string]any{"id": "r1", "title": "Row", "videos": []any{map[string]any{"url": "s1"}}}}})
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	cache, cfg := newMemCache(), testConfig(srv.URL)
	admin := func(context.Context) (Admin, error) { return Admin{Enabled: true}, nil }
	algo := "signals"
	raw, _ := json.Marshal(Settings{Enabled: true, AlgorithmID: &algo})
	cache.Set(ctx, settingsKey("u"), string(raw), time.Minute)
	store, b := NewPageStore(cache, cfg), testBuilder(srv.URL)
	b.snapshots.Shown = store.Shown
	b.snapshots.dataUsedBy = func(context.Context, string, string) map[string]bool { return map[string]bool{"shown": true} }
	home := NewHome(cfg, admin, NewSettingsService(nil, cache, cfg, admin), nil, b, store, b.metrics)
	home.Get(ctx, "u", 5, "", "en", "UTC")
	if first := <-sent; len(first) != 0 {
		t.Fatalf("the first page already had %v", first)
	}
	home.Get(ctx, "u", 5, "", "en", "UTC")
	select {
	case next := <-sent:
		if len(next) != 1 || next[0].(map[string]any)["video_url"] != "s1" {
			t.Fatalf("the next page was told %v", next)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no next page was prepared")
	}
}
