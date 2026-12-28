package api

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
)

func TestTheRecommenderGetsBackWhatItSaidToKeep(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var sent recommender.ShortsRequest
	said := `{"memory":"first"}`
	g := guideAgainst(t, recommender.Settings{}, func(req recommender.ShortsRequest) string {
		sent = req
		return strings.Replace(said, "{", `{"videos":[{"url":"`+req.Candidates[0].URL+`"}],`, 1)
	})
	g.s.DB = pool
	defer pool.Exec(ctx, "DELETE FROM shorts_taste WHERE user_id = $1", g.user)
	page := func() string {
		t.Helper()
		taste, _ := g.s.shortsTaste(ctx, g.user)
		if _, ok := choose(t, g, shortsOf("cats", 5), nil, taste); !ok {
			t.Fatal("nothing chosen")
		}
		return sent.Memory
	}
	page()
	if _, kept := g.s.shortsTaste(ctx, g.user); kept {
		t.Error("a memory was kept for someone of whom nothing is")
	}
	watched := watchedShorts([]shortPlayed{{URL: "https://www.youtube.com/shorts/aaaaaaaaaaa", Title: "Hand cut joinery", Duration: 20, Watched: 20}}, nil, time.Now())
	if _, err := g.s.learnShorts(ctx, g.user, watched, func(*recommend.ShortsTaste) {}, true, 1); err != nil {
		t.Fatal(err)
	}
	page()
	said = `{"subjects":[]}`
	if got := page(); got != "first" {
		t.Errorf("sent %q back", got)
	}
	if got := page(); got != "first" {
		t.Errorf("an answer without a memory lost it: %q", got)
	}
	g.settings.IgnoredSignals = []string{"channel:UCquiet"}
	if got := page(); got != "" {
		t.Errorf("sent %q, which still holds what the person left out since", got)
	}
	if left, _ := g.s.shortsTaste(ctx, g.user); left.Memory != nil {
		t.Error("what may no longer be sent is still kept")
	}
	said = `{"memory":"second"}`
	page()
	if got := page(); got != "second" {
		t.Errorf("sent %q back after something was left out", got)
	}
	g.settings.RetentionDays = map[string]int{shortsHistory: 30}
	page()
	if left, _ := g.s.shortsTaste(ctx, g.user); left.Memory != nil || page() != "" {
		t.Error("viewings to be forgotten after a month are kept in a memory")
	}
	g.settings.RetentionDays, said = nil, `{"memory":"`+strings.Repeat("a", shortsMemoryMost+1)+`"}`
	page()
	if left, _ := g.s.shortsTaste(ctx, g.user); left.Memory != nil {
		t.Error("a memory of any size is kept")
	}
}
