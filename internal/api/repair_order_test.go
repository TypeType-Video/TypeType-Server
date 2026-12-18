package api

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	"typetype.dev/server/internal/cache"
	"typetype.dev/server/internal/config"
	"typetype.dev/server/internal/db"
)

// TestVideosThatFailLetTheOthersBeRepaired needs PostgreSQL and Dragonfly (TEST_DATABASE_URL, TEST_DRAGONFLY_URL): a list
// whose first videos can no longer be read still gets its other videos refreshed.
func TestVideosThatFailLetTheOthersBeRepaired(t *testing.T) {
	dsn, redis := os.Getenv("TEST_DATABASE_URL"), os.Getenv("TEST_DRAGONFLY_URL")
	if dsn == "" || redis == "" {
		t.Skip("TEST_DATABASE_URL or TEST_DRAGONFLY_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	c, err := cache.Open(redis)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	log := slog.New(slog.DiscardHandler)
	s := New(&config.Config{YoutubeProxyURL: "http://127.0.0.1:1", SubtitleService: "http://127.0.0.1:1"}, pool, c, log)
	user := fmt.Sprintf("repair-order-%d", time.Now().UnixNano())
	t.Cleanup(func() { pool.Exec(ctx, "DELETE FROM favorites WHERE user_id = $1", user) })
	save := func(id string, refreshed int64) string {
		url := "https://www.youtube.com/watch?v=" + id
		if _, err := pool.Exec(ctx, `INSERT INTO favorites (user_id, video_url, favorited_at, `+mediaCols+`, metadata_refreshed_at)
VALUES ($1, $2, 1, 'Saved', 'thumb', 60, 'Channel', 'channel', 'avatar', 10, 1, $3)`, user, url, refreshed); err != nil {
			t.Fatal(err)
		}
		return url
	}
	for i := range 8 {
		save(fmt.Sprintf("dddddddddd%d", i), 0)
	}
	good := save("gggggggggg1", 1)
	publicLocal.put("stream:v7:"+good, &streamResponse{Title: "Saved", ViewCount: 5000}, time.Minute)
	for range 2 {
		s.repairBatch(user, savedTables[2], "", map[string]bool{})
	}
	var views int64
	if err := pool.QueryRow(ctx, "SELECT view_count FROM favorites WHERE user_id = $1 AND video_url = $2", user, good).Scan(&views); err != nil || views != 5000 {
		t.Fatalf("views = %d after two visits, want 5000 (%v)", views, err)
	}
}
