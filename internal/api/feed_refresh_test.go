package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/youtube"
)

func testFeeds() *feeds {
	return &feeds{current: map[string]*feedSnapshot{}, previous: map[string]*feedSnapshot{}, preparing: map[string]feedPreparation{},
		building: map[string]chan struct{}{}, again: map[string]bool{}, touched: map[string]time.Time{}, stay: map[string]time.Time{},
		freshness: 12 * time.Minute, activeWin: time.Hour}
}

func TestRefusedChannelWaitGrowsUpToTheFreshness(t *testing.T) {
	f := testFeeds()
	for refusals, want := range map[int]time.Duration{1: time.Minute, 2: 2 * time.Minute, 4: 8 * time.Minute, 5: 12 * time.Minute, 90: 12 * time.Minute} {
		if got := f.channelWait(channelVideos{refusals: refusals}); got != want {
			t.Errorf("wait after %d refusals = %v, want %v", refusals, got, want)
		}
	}
	now := time.Now()
	for name, c := range map[string]struct {
		uploaded time.Time
		want     time.Duration
	}{"a video this week": {now.Add(-5 * 24 * time.Hour), f.freshness}, "nothing for two months": {now.Add(-60 * 24 * time.Hour), time.Hour}} {
		cv := channelVideos{ok: true, at: now, videos: []youtube.VideoItem{{ID: "v", Uploaded: c.uploaded.UnixMilli()}}}
		if got := f.channelWait(cv); got != c.want {
			t.Errorf("%s: wait = %v, want %v", name, got, c.want)
		}
	}
}

func TestFeedIsDueWhenARefusedChannelMayBeAskedAgain(t *testing.T) {
	f := testFeeds()
	now := time.Now()
	built := now.Add(-2 * time.Minute)
	answered := channelVideos{ok: true, at: built}
	refused := channelVideos{refusals: 1, at: built}
	again := channelVideos{refusals: 3, at: built}
	for name, c := range map[string]struct {
		main, live channelVideos
		built      time.Time
		want       bool
	}{
		"every channel answered":  {answered, answered, built, false},
		"refused once":            {refused, answered, built, true},
		"refused on the live tab": {answered, refused, built, true},
		"refused three times":     {again, answered, built, false},
		"older than fresh":        {answered, answered, now.Add(-13 * time.Minute), true},
	} {
		snap := &feedSnapshot{generatedAt: c.built.UnixMilli(), retryAt: earliest(f.nextAsk(c.main, c.built), f.nextAsk(c.live, c.built))}
		if got := f.due(snap, now); got != c.want {
			t.Errorf("%s: due = %v, want %v", name, got, c.want)
		}
	}
}

func TestUnchangedFeedKeepsItsGeneration(t *testing.T) {
	f := testFeeds()
	list := func(ids ...string) *feedSnapshot {
		s := &feedSnapshot{}
		for _, id := range ids {
			s.videos = append(s.videos, feedVideo{VideoItem: &youtube.VideoItem{ID: id}})
		}
		return s
	}
	first, same, newer := list("b", "a"), list("b", "a"), list("c", "b", "a")
	f.publish("u", nil, first)
	f.publish("u", first, same)
	if same.generation != first.generation || f.current["u"] != same || f.previous["u"] != nil {
		t.Fatalf("an unchanged feed moved to generation %d from %d", same.generation, first.generation)
	}
	f.publish("u", same, newer)
	if newer.generation == first.generation || f.previous["u"] != same {
		t.Fatalf("a feed with a new video kept generation %d", newer.generation)
	}
}

// TestRefusedChannelComesBackWithoutWaitingForTheFreshness runs against the test database (TEST_DATABASE_URL).
func TestRefusedChannelComesBackWithoutWaitingForTheFreshness(t *testing.T) {
	s, user, _ := accountTest(t, func(*Server, *Router) {})
	ctx := context.Background()
	const steady, shy = "https://www.youtube.com/channel/UCsteady", "https://www.youtube.com/channel/UCshy"
	for _, u := range []string{steady, shy} {
		if _, err := s.DB.Exec(ctx, "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)", user, u); err != nil {
			t.Fatal(err)
		}
	}
	today := time.Now().UnixMilli()
	answers, calls, refusing := map[string][]string{steady: {"a"}, shy: {"b"}}, map[string]int{}, false
	f := testFeeds()
	f.s, f.queue = s, newFeedQueue(1, testPace, func(u string) bool { return f.askChannel(u) })
	f.channel = func(_ context.Context, raw, _ string) (*youtube.Channel, error) {
		calls[raw]++
		if refusing && raw == shy {
			return nil, errors.New("this channel does not exist")
		}
		ch := &youtube.Channel{}
		for _, id := range answers[raw] {
			ch.Videos = append(ch.Videos, youtube.VideoItem{ID: id, URL: "https://www.youtube.com/watch?v=" + id, Uploaded: today})
		}
		return ch, nil
	}
	ids := func(snap *feedSnapshot) string {
		var out []string
		for _, v := range snap.videos {
			out = append(out, v.ID)
		}
		return strings.Join(out, " ")
	}
	expire := func(age time.Duration) {
		f.channels.Range(func(k, v any) bool {
			cv := v.(*heldChannel).channelVideos
			cv.at = cv.at.Add(-age)
			f.channels.Store(k, holdChannel(cv))
			return true
		})
	}
	first := f.build(ctx, user, nil)
	if ids(first) != "a b" || !first.retryAt.IsZero() {
		t.Fatalf("first feed %q, retry at %v", ids(first), first.retryAt)
	}
	expire(13 * time.Minute)
	answers[shy], refusing = []string{"c", "b"}, true
	if first.partial {
		t.Fatal("a feed with every channel read is called partial")
	}
	held := f.build(ctx, user, first)
	if ids(held) != "a b" || held.retryAt.IsZero() || f.due(held, time.Now()) || !f.due(held, time.Now().Add(61*time.Second)) {
		t.Fatalf("refused feed %q, retry at %v", ids(held), held.retryAt)
	}
	asked := calls[steady]
	expire(61 * time.Second)
	refusing = false
	if back := f.build(ctx, user, held); ids(back) != "a b c" || !back.retryAt.IsZero() {
		t.Fatalf("feed after the retry %q, retry at %v", ids(back), back.retryAt)
	}
	if calls[steady] != asked {
		t.Fatalf("the retry asked an answering channel again")
	}
}

// TestComingBackShowsTheNewVideos runs against the test database (TEST_DATABASE_URL).
func TestComingBackShowsTheNewVideos(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) { rt.Handle("GET", "/subscriptions/feed", s.authed(s.subscriptionFeed)) })
	const channel = "https://www.youtube.com/channel/UCone"
	if _, err := s.DB.Exec(context.Background(), "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)", user, channel); err != nil {
		t.Fatal(err)
	}
	video := func(id string) youtube.VideoItem {
		return youtube.VideoItem{ID: id, URL: "https://www.youtube.com/watch?v=" + id, UploaderURL: channel}
	}
	for name, c := range map[string]struct {
		slow       bool
		want       string
		refreshing bool
	}{"quick rebuild": {false, "new", false}, "slow rebuild": {true, "old", true}} {
		release := make(chan struct{})
		if !c.slow {
			close(release)
		}
		f := testFeeds()
		f.s, f.queue = s, newFeedQueue(2, testPace, func(u string) bool { return f.askChannel(u) })
		f.building, f.again, f.touched = map[string]chan struct{}{}, map[string]bool{}, map[string]time.Time{}
		old := video("old")
		f.current[user] = &feedSnapshot{generation: 1, generatedAt: time.Now().Add(-8 * time.Hour).UnixMilli(), videos: []feedVideo{{&old, []string{channel}}}}
		f.gen = 1
		f.channel = func(context.Context, string, string) (*youtube.Channel, error) {
			<-release
			return &youtube.Channel{Videos: []youtube.VideoItem{video("new")}}, nil
		}
		s.feeds = f
		var page struct {
			Videos     []youtube.VideoItem `json:"videos"`
			Refreshing bool                `json:"refreshing"`
		}
		json.Unmarshal(call("GET", "/subscriptions/feed", "").Body.Bytes(), &page)
		if len(page.Videos) != 1 || page.Videos[0].ID != c.want || page.Refreshing != c.refreshing {
			t.Errorf("%s: got %+v refreshing %v, want %q refreshing %v", name, page.Videos, page.Refreshing, c.want, c.refreshing)
		}
		f.mu.Lock()
		built := f.building[user]
		f.mu.Unlock()
		if c.slow {
			close(release)
			<-built
		}
	}
}

// TestAFeedNobodyCouldReadIsStillPreparing runs against the test database (TEST_DATABASE_URL): a new account must not be
// told it has no videos because YouTube refused the server.
func TestAFeedNobodyCouldReadIsStillPreparing(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) { rt.Handle("GET", "/subscriptions/feed", s.authed(s.subscriptionFeed)) })
	f := testFeeds()
	f.building, f.again, f.touched = map[string]chan struct{}{}, map[string]bool{}, map[string]time.Time{}
	f.queue = newFeedQueue(1, testPace, func(string) bool { return false })
	s.feeds = f
	for name, c := range map[string]struct {
		retryAt time.Time
		want    int
	}{"refused": {time.Now().Add(time.Minute), 202}, "channels without videos": {time.Time{}, 200}} {
		f.current[user] = &feedSnapshot{generation: 1, generatedAt: time.Now().UnixMilli(), retryAt: c.retryAt}
		if w := call("GET", "/subscriptions/feed", ""); w.Code != c.want {
			t.Errorf("%s: answered %d, want %d", name, w.Code, c.want)
		}
	}
}

// TestAUserComingBackFindsTheFeedWhereItIs runs against the test database (TEST_DATABASE_URL): the server goes on reading
// the channels of a user who left the page, and says how far it is.
func TestAUserComingBackFindsTheFeedWhereItIs(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) { rt.Handle("GET", "/subscriptions/feed", s.authed(s.subscriptionFeed)) })
	const channels = 20
	for i := range channels {
		if _, err := s.DB.Exec(context.Background(), "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)",
			user, fmt.Sprintf("https://www.youtube.com/channel/UCback%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	f := testFeeds()
	f.building, f.again, f.touched = map[string]chan struct{}{}, map[string]bool{}, map[string]time.Time{}
	f.s, f.queue = s, newFeedQueue(1, feedPace{start: 40, top: 40, low: 40, hold: time.Second, longest: time.Second}, func(u string) bool { return f.askChannel(u) })
	f.channel = func(_ context.Context, raw, _ string) (*youtube.Channel, error) {
		return &youtube.Channel{Videos: []youtube.VideoItem{{ID: raw, URL: raw, Uploaded: time.Now().UnixMilli()}}}, nil
	}
	s.feeds = f
	ask := func() (int, feedPreparingBody) {
		w := call("GET", "/subscriptions/feed", "")
		var b feedPreparingBody
		json.Unmarshal(w.Body.Bytes(), &b)
		return w.Code, b
	}
	ask()
	time.Sleep(300 * time.Millisecond)
	code, first := ask()
	if code != 202 || first.Progress == nil || first.Progress.Channels != channels || first.Progress.RemainingMs <= 0 || first.Progress.Held {
		t.Fatalf("first answer %d %+v", code, first.Progress)
	}
	time.Sleep(300 * time.Millisecond)
	code, later := ask()
	if code != 202 || later.Progress == nil || later.Progress.Left >= first.Progress.Left || later.Progress.ElapsedMs <= first.Progress.ElapsedMs {
		t.Fatalf("coming back: %d %+v after %+v", code, later.Progress, first.Progress)
	}
	for start := time.Now(); code != 200; code, _ = ask() {
		if time.Since(start) > 20*time.Second {
			t.Fatalf("the feed was not ready: %d", code)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// TestAFeedMissingChannelsSaysSo runs against the test database (TEST_DATABASE_URL).
func TestAFeedMissingChannelsSaysSo(t *testing.T) {
	s, user, _ := accountTest(t, func(*Server, *Router) {})
	const read, unread = "https://www.youtube.com/channel/UCread", "https://www.youtube.com/channel/UCunread"
	for _, u := range []string{read, unread} {
		if _, err := s.DB.Exec(context.Background(), "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)", user, u); err != nil {
			t.Fatal(err)
		}
	}
	f := testFeeds()
	f.s, f.queue = s, newFeedQueue(1, feedPace{start: 1, top: 1, low: 1, hold: time.Hour, longest: time.Hour}, func(string) bool { return true })
	fresh := channelVideos{ok: true, at: time.Now(), videos: []youtube.VideoItem{{ID: "v", URL: "v", Uploaded: time.Now().UnixMilli()}}}
	f.channels.Store(read, holdChannel(fresh))
	f.channels.Store(liveTab(read), holdChannel(channelVideos{ok: true, at: time.Now()}))
	if snap := f.build(context.Background(), user, nil); len(snap.videos) != 1 || !snap.partial || snap.retryAt.IsZero() {
		t.Fatalf("%d videos, partial %v, retry at %v", len(snap.videos), snap.partial, snap.retryAt)
	}
}
