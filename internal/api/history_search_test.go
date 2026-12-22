package api

import (
	"context"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"typetype.dev/server/internal/db"
)

// TestHistorySearchCountsItsMatches needs PostgreSQL (TEST_DATABASE_URL): the total covers every match, on the first
// page, on a later one and past the last one.
func TestHistorySearchCountsItsMatches(t *testing.T) {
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
	user := "history-search-" + contentPlaybackNonce()
	t.Cleanup(func() { pool.Exec(ctx, "DELETE FROM history WHERE user_id = $1", user) })
	for i := range 7 {
		title, channel := "Garden "+strconv.Itoa(i), "Someone"
		if i >= 4 {
			title = "Kitchen " + strconv.Itoa(i)
		}
		if i == 6 {
			channel = "The GARDEN channel"
		}
		if _, err := pool.Exec(ctx, `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, channel_avatar, duration, progress, watched_at, metadata_refreshed_at)
VALUES ($1, $2, $3, $4, 'https://i/t.jpg', $5, 'https://www.youtube.com/channel/UCx', 'https://i/a.jpg', 60, 0, $6, 9999999999999)`,
			user+strconv.Itoa(i), user, "https://www.youtube.com/watch?v=searchtest"+strconv.Itoa(i), title, channel, 1000+i); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		query, total string
		first        string
		items        int
	}{
		{"?limit=3", "7", "Kitchen 6", 3},
		{"?limit=3&offset=6", "7", "Garden 0", 1},
		{"?q=garden&limit=2", "5", "Kitchen 6", 2},
		{"?q=garden&limit=2&offset=4", "5", "Garden 0", 1},
		{"?q=garden&limit=2&offset=40", "5", "", 0},
		{"?q=garden&from=1002&to=1004", "2", "Garden 3", 2},
		{"?q=nothing", "0", "", 0},
	} {
		w := httptest.NewRecorder()
		s.historyList(w, httptest.NewRequest("GET", "/history"+c.query, nil), user)
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("X-Total-Count") != c.total || strings.Count(body, `"title":`) != c.items {
			t.Errorf("%s: %d total %s, %s", c.query, w.Code, w.Header().Get("X-Total-Count"), body)
		}
		if c.first != "" && !strings.HasPrefix(body[strings.Index(body, `"title":"`)+9:], c.first+`"`) {
			t.Errorf("%s: starts with %s", c.query, body)
		}
	}
}
