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
	"typetype.dev/server/internal/portability"
	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/youtube"
)

// accountTest is a server on the test database with one fresh account and the routes register adds.
func accountTest(t *testing.T, register func(*Server, *Router)) (*Server, string, func(method, path, body string) *httptest.ResponseRecorder) {
	t.Helper()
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
	s := &Server{DB: pool, Auth: auth.NewService(pool, "account-test-secret", auth.SessionConfigFromEnv())}
	rt := NewRouter()
	register(s, rt)
	user, err := s.Auth.Register(ctx, "account-"+contentPlaybackNonce()+"@test", "a password", "user")
	if err != nil {
		t.Fatal(err)
	}
	userID, _, err := s.Auth.Verify(ctx, user.Access)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"hidden_videos", "disliked_videos", "history", "favorites", "progress", "subscriptions", "settings", "sessions"} {
			pool.Exec(ctx, "DELETE FROM "+table+" WHERE user_id = $1", userID)
		}
		pool.Exec(ctx, "DELETE FROM users WHERE id = $1", userID)
	})
	return s, userID, func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+user.Access)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if method != "GET" {
			userMemos.invalidate()
		}
		return w
	}
}

func TestHiddenVideosLeaveOnlyTheirRow(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) {
		s.hiddenVideoRoutes(rt)
		s.historyRoutes(rt)
		s.backupRoutes(rt)
		rt.Handle("GET", "/subscriptions/feed", s.authed(s.subscriptionFeed))
	})
	ctx, now := context.Background(), time.Now().UnixMilli()
	const a, b = "https://www.youtube.com/watch?v=aaaaaaaaaaa", "https://www.youtube.com/watch?v=bbbbbbbbbbb"
	const channel = "https://www.youtube.com/channel/UCone"
	watch := func(id, url string, at int64) {
		if _, err := s.DB.Exec(ctx, `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, channel_avatar, duration, progress, watched_at)
VALUES ($1, $2, $3, 't', '', '', '', 'x', 100, 40, $4)`, user+id, user, url, at); err != nil {
			t.Fatal(err)
		}
	}
	watch("a", a, now-1000)
	watch("b", b, now-2000)
	s.feeds = &feeds{s: s, current: map[string]*feedSnapshot{user: {generation: 1, generatedAt: now,
		videos: []feedVideo{{&youtube.VideoItem{ID: "a", URL: a, UploaderURL: channel}, []string{channel}},
			{&youtube.VideoItem{ID: "b", URL: b, UploaderURL: channel}, []string{channel}}}}},
		previous: map[string]*feedSnapshot{}, building: map[string]chan struct{}{}, again: map[string]bool{}, touched: map[string]time.Time{}, freshness: time.Hour}
	feed := func() string {
		var page struct {
			Videos []youtube.VideoItem `json:"videos"`
		}
		json.Unmarshal(call("GET", "/subscriptions/feed", "").Body.Bytes(), &page)
		out := ""
		for _, v := range page.Videos {
			out += v.ID
		}
		return out
	}
	resumable := func() string {
		var items []historyItem
		json.Unmarshal(call("GET", "/history", "").Body.Bytes(), &items)
		out := ""
		for _, it := range items {
			if !it.HiddenFromContinue {
				out += strings.TrimPrefix(it.ID, user)
			}
		}
		return out
	}
	hide := func(place, url, hidden string) {
		if w := call("PUT", "/hidden-videos", `{"url":"`+url+`","place":"`+place+`","hidden":`+hidden+`}`); w.Code != http.StatusNoContent {
			t.Fatalf("hide: %d %s", w.Code, w.Body)
		}
	}
	if w := call("PUT", "/hidden-videos", `{"url":"`+a+`","place":"home","hidden":true}`); w.Code != http.StatusBadRequest {
		t.Fatalf("an unknown row: %d", w.Code)
	}

	hide("continue", "https://youtu.be/aaaaaaaaaaa", "true")
	if r, f := resumable(), feed(); r != "b" || f != "ab" {
		t.Fatalf("after continue: %q in progress, feed %q", r, f)
	}
	rows := []recommender.Row{{ID: "c", Reason: "continue", VideoURLs: []string{a}}, {ID: "t", Reason: "topic", VideoURLs: []string{a, b}}}
	if kept, err := s.withoutContinueHidden(ctx, user, rows); err != nil || len(kept) != 1 || kept[0].ID != "t" || len(kept[0].VideoURLs) != 2 {
		t.Fatalf("recommender rows: %+v %v", kept, err)
	}
	hide("subscriptions", b, "true")
	if r, f := resumable(), feed(); r != "b" || f != "a" {
		t.Fatalf("after subscriptions: %q in progress, feed %q", r, f)
	}

	filters := []portability.Category{portability.ContentFilters}
	archive, err := portability.CreateSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Delete()
	if err := (portabilityPort{s}).Export(ctx, user, filters, archive); err != nil {
		t.Fatal(err)
	}
	var backup backupFile
	if err := json.Unmarshal(call("GET", "/backup/typetype?categories=contentFilters", "").Body.Bytes(), &backup); err != nil {
		t.Fatal(err)
	}
	hide("subscriptions", b, "false")
	hide("continue", "https://youtu.be/aaaaaaaaaaa", "false")
	if r, f := resumable(), feed(); r != "ab" || f != "ab" {
		t.Fatalf("after undo: %q in progress, feed %q", r, f)
	}
	if n, err := s.restoreBackup(ctx, user, &backup, map[string]bool{"contentFilters": true}); err != nil || n["hiddenVideos"] != 2 {
		t.Fatalf("restore: %v %v", n, err)
	}
	userMemos.invalidate()
	if r, f := resumable(), feed(); r != "b" || f != "a" {
		t.Fatalf("after restore: %q in progress, feed %q", r, f)
	}
	s.DB.Exec(ctx, "DELETE FROM hidden_videos WHERE user_id = $1", user)
	none := func(portability.Category, int64) error { return nil }
	if n, err := (portabilityPort{s}).Import(ctx, user, archive, portability.ImportRequest{Categories: filters, DuplicatePolicy: "keep"}, none, none); err != nil || n["contentFilters"] != 2 {
		t.Fatalf("import: %v %v", n, err)
	}
	userMemos.invalidate()
	if r, f := resumable(), feed(); r != "b" || f != "a" {
		t.Fatalf("after import: %q in progress, feed %q", r, f)
	}

	watch("a2", a, time.Now().UnixMilli()+1000)
	if got := resumable(); got != "a2b" {
		t.Fatalf("watching again must bring it back: %q", got)
	}
	if kept, _ := s.withoutContinueHidden(ctx, user, rows[:1]); len(kept) != 1 {
		t.Fatal("watching again must bring it back in the recommender's row")
	}
}
