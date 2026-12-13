package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/auth"
	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/youtube"
)

func TestAllInKeepsVideosSharedWithAShownChannel(t *testing.T) {
	hidden := map[string]bool{db.CanonicalChannelURL("https://www.youtube.com/channel/UCnoisy"): true}
	canon := map[string]string{}
	if !allIn([]string{"https://www.youtube.com/channel/UCnoisy"}, hidden, canon) {
		t.Fatal("a video only from a hidden channel must leave All")
	}
	if allIn([]string{"https://www.youtube.com/channel/UCnoisy", "https://www.youtube.com/channel/UCquiet"}, hidden, canon) {
		t.Fatal("a video a shown channel also posted must stay in All")
	}
	if allIn(nil, hidden, canon) {
		t.Fatal("a video without a source must stay")
	}
}

func TestGroupsHiddenFromAll(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	s := &Server{DB: pool, Auth: auth.NewService(pool, "groups-hidden-test-secret", auth.SessionConfigFromEnv())}
	rt := NewRouter()
	s.groupRoutes(rt)
	rt.Handle("GET", "/subscriptions/feed", s.authed(s.subscriptionFeed))
	user, err := s.Auth.Register(ctx, "groups-"+contentPlaybackNonce()+"@test", "a password", "user")
	if err != nil {
		t.Fatal(err)
	}
	userID, _, err := s.Auth.Verify(ctx, user.Access)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"subscription_group_memberships", "subscription_groups", "subscriptions", "sessions"} {
			pool.Exec(ctx, "DELETE FROM "+table+" WHERE user_id = $1", userID)
		}
		pool.Exec(ctx, "DELETE FROM users WHERE id = $1", userID)
	})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+user.Access)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w
	}
	noisy, quiet := "https://www.youtube.com/channel/UCnoisy", "https://www.youtube.com/channel/UCquiet"
	for _, u := range []string{noisy, quiet} {
		pool.Exec(ctx, "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 1)", userID, u)
	}
	w := call("POST", "/subscriptions/groups", `{"name":"Daily","hiddenFromAll":true}`)
	var group groupItem
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &group) != nil || !group.HiddenFromAll {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if w := call("PUT", "/subscriptions/groups/"+group.ID+"/channels", `{"channelUrl":"`+noisy+`"}`); w.Code != http.StatusNoContent {
		t.Fatalf("membership: %d %s", w.Code, w.Body)
	}
	now := time.Now().UnixMilli()
	video := func(id, channel string) youtube.VideoItem {
		return youtube.VideoItem{ID: id, URL: "https://www.youtube.com/watch?v=" + id, UploaderURL: channel}
	}
	s.feeds = &feeds{s: s, current: map[string]*feedSnapshot{userID: {generation: 1, generatedAt: now,
		videos:  []youtube.VideoItem{video("n1", noisy), video("q1", quiet), video("both", noisy)},
		sources: map[string][]string{"https://www.youtube.com/watch?v=n1": {noisy}, "https://www.youtube.com/watch?v=q1": {quiet}, "https://www.youtube.com/watch?v=both": {noisy, quiet}}}},
		previous: map[string]*feedSnapshot{}, building: map[string]chan struct{}{}, again: map[string]bool{}, touched: map[string]time.Time{}, freshness: time.Hour}
	ids := func(query string) string {
		w := call("GET", "/subscriptions/feed"+query, "")
		var page struct {
			Videos []youtube.VideoItem `json:"videos"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil {
			t.Fatalf("feed %s: %d %s", query, w.Code, w.Body)
		}
		out := []string{}
		for _, v := range page.Videos {
			out = append(out, v.ID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(""); got != "q1,both" {
		t.Fatalf("All keeps a hidden group's own videos: %s", got)
	}
	if got := ids("?groupId=" + group.ID); got != "n1,both" {
		t.Fatalf("the hidden group still shows its videos: %s", got)
	}
	if w := call("PUT", "/subscriptions/groups/"+group.ID, `{}`); w.Code != http.StatusBadRequest {
		t.Fatalf("an empty change: %d", w.Code)
	}
	if w := call("PUT", "/subscriptions/groups/"+group.ID, `{"hiddenFromAll":false}`); w.Code != http.StatusNoContent {
		t.Fatalf("show again: %d %s", w.Code, w.Body)
	}
	if got := ids(""); got != "n1,q1,both" {
		t.Fatalf("a shown group is back in All: %s", got)
	}
	var listed []groupItem
	if w := call("GET", "/subscriptions/groups", ""); json.Unmarshal(w.Body.Bytes(), &listed) != nil || len(listed) != 1 || listed[0].HiddenFromAll || listed[0].Name != "Daily" {
		t.Fatalf("list: %s", w.Body)
	}
}
