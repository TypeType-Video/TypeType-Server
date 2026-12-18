package api

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/db"
)

// TestHistoryKeepsWhatTheServerKnows needs PostgreSQL (TEST_DATABASE_URL): a viewing saved without its title gets it
// from the page the server just opened, an old one is repaired, and a complete one is not asked again.
func TestHistoryKeepsWhatTheServerKnows(t *testing.T) {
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
	s := &Server{DB: pool}
	user := "history-metadata-" + contentPlaybackNonce()
	t.Cleanup(func() { pool.Exec(ctx, "DELETE FROM history WHERE user_id = $1", user) })
	published := int64(1700000000000)
	open := func(id, title string) string {
		url := "https://www.youtube.com/watch?v=" + id
		publicLocal.put("stream:v7:"+url, &streamResponse{Title: title, ThumbnailURL: "https://i/t.jpg", UploaderName: "Channel",
			UploaderURL: "https://www.youtube.com/channel/UCx", UploaderAvatarURL: "https://i/a.jpg", Duration: 90, ViewCount: 1234,
			PublishedAt: &published}, time.Minute)
		return url
	}
	row := func(url string) (title, channel string, views, at, refreshed int64) {
		if err := pool.QueryRow(ctx, "SELECT title, channel_name, view_count, published_at, metadata_refreshed_at FROM history WHERE user_id = $1 AND url = $2",
			user, url).Scan(&title, &channel, &views, &at, &refreshed); err != nil {
			t.Fatal(err)
		}
		return
	}

	added := open("hhhhhhhhhh1", "Restricted video")
	w := httptest.NewRecorder()
	s.historyAdd(w, httptest.NewRequest("POST", "/history", strings.NewReader(
		`{"url":"`+added+`","title":"","thumbnail":"","channelName":"","channelUrl":"","duration":0,"progress":0}`)), user)
	if w.Code != 201 || !strings.Contains(w.Body.String(), `"title":"Restricted video"`) {
		t.Fatalf("added %d %s", w.Code, w.Body)
	}
	if title, channel, views, at, _ := row(added); title != "Restricted video" || channel != "Channel" || views != 1234 || at != published {
		t.Fatalf("saved %q %q %d %d", title, channel, views, at)
	}

	historyPageWaits = []time.Duration{50 * time.Millisecond, 50 * time.Millisecond}
	late := "https://www.youtube.com/watch?v=hhhhhhhhhh4"
	w = httptest.NewRecorder()
	s.historyAdd(w, httptest.NewRequest("POST", "/history", strings.NewReader(
		`{"url":"`+late+`","title":"","thumbnail":"","channelName":"","channelUrl":"","duration":0,"progress":0}`)), user)
	open("hhhhhhhhhh4", "Late page")
	for range 100 {
		if title, _, _, _, _ := row(late); title == "Late page" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if title, _, _, _, _ := row(late); title != "Late page" {
		t.Fatalf("a page read after the viewing was saved: %q", title)
	}

	save := func(url, title string, views int64) {
		if _, err := pool.Exec(ctx, `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, duration, progress,
watched_at, view_count) VALUES ($1, $5, $2, $3, 'https://i/t.jpg', 'Saved channel', '', 10, 5, 1, $4)`, user+url, url, title, views, user); err != nil {
			t.Fatal(err)
		}
	}
	old, full := open("hhhhhhhhhh2", "Repaired title"), open("hhhhhhhhhh3", "Another title")
	save(old, "YouTube video hhhhhhhhhh2", 0)
	save(full, "Complete", 7)
	s.repairHistory(ctx, user, []string{old, full})
	if title, _, views, _, refreshed := row(old); title != "Repaired title" || views != 1234 || refreshed == 0 {
		t.Fatalf("repaired %q %d %d", title, views, refreshed)
	}
	if title, _, _, _, refreshed := row(full); title != "Complete" || refreshed != 0 {
		t.Fatalf("a complete viewing was asked again: %q %d", title, refreshed)
	}
}
