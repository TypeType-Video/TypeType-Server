package api

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

func numbered(from, to int) []youtube.VideoItem {
	var out []youtube.VideoItem
	for n := from; n >= to; n-- {
		out = append(out, youtube.VideoItem{ID: strconv.Itoa(n), URL: "https://www.youtube.com/watch?v=" + strconv.Itoa(n), Uploaded: int64(n)})
	}
	return out
}

func span(cv channelVideos) string {
	if len(cv.videos) == 0 {
		return "none"
	}
	return fmt.Sprintf("%s-%s (%d) next=%q cut=%v", cv.videos[0].ID, cv.videos[len(cv.videos)-1].ID, len(cv.videos), cv.next, cv.cut)
}

func TestARefreshKeepsTheOlderVideos(t *testing.T) {
	held := channelVideos{videos: numbered(100, 41), next: "older", ok: true}
	without := func(videos []youtube.VideoItem, id string) []youtube.VideoItem {
		return slices.DeleteFunc(slices.Clone(videos), func(v youtube.VideoItem) bool { return v.ID == id })
	}
	for name, c := range map[string]struct {
		last channelVideos
		page []youtube.VideoItem
		kept int
		want string
	}{
		"nothing new":                       {held, numbered(100, 71), 90, `100-41 (60) next="older" cut=false`},
		"two new videos":                    {held, numbered(102, 73), 90, `102-41 (62) next="older" cut=false`},
		"two new videos, full":              {held, numbered(102, 73), 60, `102-43 (60) next="" cut=true`},
		"a removed video":                   {held, without(numbered(100, 70), "90"), 90, `100-41 (59) next="older" cut=false`},
		"away for long":                     {held, numbered(200, 171), 90, `200-171 (30) next="page2" cut=false`},
		"one page asked":                    {held, numbered(100, 71), 30, `100-71 (30) next="page2" cut=false`},
		"cut before, more is kept now":      {channelVideos{videos: numbered(100, 41), cut: true}, numbered(100, 71), 120, `100-41 (60) next="page2" cut=false`},
		"cut before, one video was removed": {channelVideos{videos: numbered(100, 42), cut: true}, numbered(100, 71), 60, `100-42 (59) next="" cut=true`},
		"first answer":                      {channelVideos{}, numbered(100, 71), 90, `100-71 (30) next="page2" cut=false`},
	} {
		if got := span(refreshed(c.last, c.page, "page2", c.kept)); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	if span(held) != `100-41 (60) next="older" cut=false` {
		t.Fatalf("a refresh changed the videos other feeds read: %s", span(held))
	}
}

// TestOlderVideosAreReadOnceBehindTheFeed runs against the test database (TEST_DATABASE_URL).
func TestOlderVideosAreReadOnceBehindTheFeed(t *testing.T) {
	s, user, _ := accountTest(t, func(*Server, *Router) {})
	ctx := context.Background()
	s.Admin = store.NewAdmin(s.DB)
	before, err := s.Admin.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Admin.Upsert(ctx, before) })
	keep := func(n int) {
		st, _ := s.Admin.Get(ctx)
		st.SubscriptionVideosPerChannel = n
		if _, err := s.Admin.Upsert(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	const long, short = "https://www.youtube.com/channel/UClong", "https://www.youtube.com/channel/UCshort"
	size := map[string]int{long: 200, short: 40}
	for u := range size {
		if _, err := s.DB.Exec(ctx, "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)", user, u); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	first, older := 0, 0
	f := testFeeds()
	f.s, f.queue = s, newFeedQueue(2, testPace, func(u string) bool { return f.askChannel(u) })
	go f.queue.runLater(f.askOlder)
	f.channel = func(_ context.Context, raw, page string) (*youtube.Channel, error) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasSuffix(raw, "/streams") {
			return &youtube.Channel{}, nil
		}
		top := size[raw]
		if page == "" {
			first++
		} else {
			older++
			top, _ = strconv.Atoi(page)
		}
		ch := &youtube.Channel{Videos: numbered(top, max(1, top-29))}
		for i := range ch.Videos {
			ch.Videos[i].URL += raw
		}
		if top > 30 {
			next := strconv.Itoa(top - 30)
			ch.NextPage = &next
		}
		return ch, nil
	}
	settled := func(want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for len(f.build(ctx, user, nil).videos) != want {
			if time.Now().After(deadline) {
				t.Fatalf("the feed holds %d videos, want %d", len(f.build(ctx, user, nil).videos), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
	}
	calls := func(wantFirst, wantOlder int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if first != wantFirst || older != wantOlder {
			t.Fatalf("%d first pages and %d older ones asked, want %d and %d", first, older, wantFirst, wantOlder)
		}
	}
	keep(30)
	settled(60)
	calls(2, 0)
	shown := f.build(ctx, user, nil)
	if f.due(shown, time.Now()) {
		t.Fatal("an unchanged setting has the feed rebuilt")
	}
	keep(90)
	if !f.due(shown, time.Now()) {
		t.Fatal("the feed waits for its freshness after the setting was raised")
	}
	settled(130)
	calls(2, 3)
	f.channels.Range(func(k, v any) bool {
		cv := v.(*heldChannel).channelVideos
		cv.at = cv.at.Add(-2 * time.Hour)
		f.channels.Store(k, holdChannel(cv))
		return true
	})
	f.build(ctx, user, f.build(ctx, user, nil))
	settled(130)
	calls(4, 3)
	keep(30)
	if n := len(f.build(ctx, user, nil).videos); n != 130 {
		t.Fatalf("%d videos before the next refresh", n)
	}
}

func TestOlderVideosWaitForEveryFeed(t *testing.T) {
	var mu sync.Mutex
	var order []string
	ask := func(url string) bool {
		mu.Lock()
		defer mu.Unlock()
		order = append(order, url)
		return false
	}
	q := newFeedQueue(1, feedPace{start: 100, top: 100, low: 200, hold: time.Second, longest: time.Second}, ask)
	var urls []string
	for i := range 20 {
		urls = append(urls, fmt.Sprint("feed", i))
	}
	done := q.put("user", urls)
	q.later("older")
	q.later("older")
	go q.runLater(ask)
	<-done
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 21 || order[20] != "older" {
		t.Fatalf("asked in the order %v", order)
	}
}
