package api

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/cache"
	"typetype.dev/server/internal/youtube"
)

func keptFeeds(f *feeds) string {
	return strings.Join(slices.Sorted(maps.Keys(f.current)), " ")
}

func TestAFeedStaysAsLongAsItsUserIsLikelyToComeBack(t *testing.T) {
	f, left := testFeeds(), time.Now()
	for user, days := range map[string]int{"daily": 13, "sometimes": 4, "once": 1} {
		f.current[user], f.previous[user] = &feedSnapshot{builtAt: left}, &feedSnapshot{}
		f.leave(user, days, left)
	}
	f.current["here"], f.previous["here"] = &feedSnapshot{}, &feedSnapshot{}
	f.touched["here"] = left
	f.leave("here", 0, left)
	f.current["building"], f.building["building"] = &feedSnapshot{}, make(chan struct{})
	f.current["never asked"] = &feedSnapshot{builtAt: left}
	for _, c := range []struct {
		after time.Duration
		want  string
	}{
		{time.Minute, "building daily here never asked sometimes"},
		{2 * time.Hour, "building daily here sometimes"},
		{13 * time.Hour, "building daily here"},
		{49 * time.Hour, "building here"},
	} {
		if f.forget(left.Add(c.after), feedAwayVideos); keptFeeds(f) != c.want {
			t.Errorf("after %v: %q, want %q", c.after, keptFeeds(f), c.want)
		}
	}
	if len(f.previous) != 1 || len(f.stay) != 0 {
		t.Errorf("%d earlier feeds and %d stays left", len(f.previous), len(f.stay))
	}
}

func TestFeedsOfAbsentUsersShareALimitedRoom(t *testing.T) {
	f, left := testFeeds(), time.Now()
	for user, days := range map[string]int{"daily": 14, "sometimes": 5, "here": 14} {
		f.current[user] = &feedSnapshot{builtAt: left, videos: make([]feedVideo, 60)}
		f.leave(user, days, left)
	}
	f.touched["here"] = left
	f.forget(left, 100)
	if keptFeeds(f) != "daily here" {
		t.Errorf("kept %q", keptFeeds(f))
	}
}

func TestChannelsNoFeedReadsAreForgotten(t *testing.T) {
	f := testFeeds()
	for _, u := range []string{"read", "idle"} {
		f.channels.Store(u, holdChannel(channelVideos{ok: true}))
	}
	idle, _ := f.held("idle")
	idle.used.Store(time.Now().Add(-2 * time.Hour).UnixNano())
	f.forgetChannels(time.Now())
	_, read := f.held("read")
	if _, kept := f.held("idle"); !read || kept {
		t.Errorf("read kept %v, idle kept %v", read, kept)
	}
}

// TestAForgottenFeedComesBackFromTheKeptAnswers runs against the test services (TEST_DATABASE_URL, TEST_DRAGONFLY_URL):
// with YouTube too slow to answer, the user still gets the feed as it was, and is told it is refreshing.
func TestAForgottenFeedComesBackFromTheKeptAnswers(t *testing.T) {
	redis := os.Getenv("TEST_DRAGONFLY_URL")
	if redis == "" {
		t.Skip("TEST_DRAGONFLY_URL not set")
	}
	s, user, call := accountTest(t, func(s *Server, rt *Router) { rt.Handle("GET", "/subscriptions/feed", s.authed(s.subscriptionFeed)) })
	c, err := cache.Open(redis)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	s.Cache = c
	ctx, now := context.Background(), time.Now()
	if days := (&feeds{s: s}).visitDays(user); days != 0 {
		t.Fatalf("a new account came %d days", days)
	}
	for day := range 20 {
		for n := range 2 {
			if _, err := s.DB.Exec(ctx, `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, duration, progress, watched_at)
				VALUES ($1, $2, $1, '', '', '', '', 0, 0, $3)`, fmt.Sprintf("%s-%d-%d", user, day, n), user, now.Add(-time.Duration(day)*24*time.Hour).UnixMilli()); err != nil {
				t.Fatal(err)
			}
		}
	}
	const channels = 300
	for i := range channels {
		url := fmt.Sprintf("https://www.youtube.com/channel/UC%s%d", user, i)
		if _, err := s.DB.Exec(ctx, "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)", user, url); err != nil {
			t.Fatal(err)
		}
		for _, tab := range []string{url, liveTab(url)} {
			raw, err := packChannel(channelVideos{ok: true, at: now.Add(-5 * time.Hour), videos: []youtube.VideoItem{{ID: tab, URL: tab, Uploaded: now.UnixMilli()}}})
			if err != nil {
				t.Fatal(err)
			}
			c.Set(ctx, feedChannelKey+tab, raw, time.Minute)
		}
	}
	f := testFeeds()
	stuck := make(chan struct{})
	defer close(stuck)
	f.s, f.queue = s, newFeedQueue(1, testPace, func(string) bool { <-stuck; return false })
	s.feeds = f
	if days := f.visitDays(user); days != feedVisitDays {
		t.Errorf("came %d days of the last two weeks", days)
	}
	start := time.Now()
	w := call("GET", "/subscriptions/feed", "")
	for w.Code == 202 && time.Since(start) < 20*time.Second {
		time.Sleep(100 * time.Millisecond)
		w = call("GET", "/subscriptions/feed", "")
	}
	var page struct {
		Videos     []youtube.VideoItem `json:"videos"`
		Refreshing bool                `json:"refreshing"`
	}
	json.Unmarshal(w.Body.Bytes(), &page)
	if w.Code != 200 || len(page.Videos) == 0 || !page.Refreshing || len(f.current[user].videos) != 2*channels {
		t.Fatalf("answered %d with %d videos, refreshing %v", w.Code, len(page.Videos), page.Refreshing)
	}
	t.Logf("%d channels back after %v", channels, time.Since(start))
}
