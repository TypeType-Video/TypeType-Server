package api

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/store"
)

// TestAClosedInstanceStillReadsItsSavedVideos needs PostgreSQL (TEST_DATABASE_URL): with guests off, the server still
// looks up a video saved by its URL alone, and a visitor without an account stays out.
func TestAClosedInstanceStillReadsItsSavedVideos(t *testing.T) {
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
	s := &Server{DB: pool, Admin: store.NewAdmin(pool), sponsor: newSponsorBlock(nil, slog.New(slog.DiscardHandler))}
	before, err := s.Admin.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	closed := before
	closed.AllowGuest = false
	if _, err := s.Admin.Upsert(ctx, closed); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Admin.Upsert(ctx, before) })
	url := "https://www.youtube.com/watch?v=ccccccccccc"
	publicLocal.put("stream:v7:"+url, &streamResponse{Title: "Liked video", UploaderName: "Channel"}, time.Minute)
	if r, _ := s.lookupStream(ctx, url); r == nil || r.Title != "Liked video" {
		t.Fatalf("the server refused its own lookup: %+v", r)
	}
	w := httptest.NewRecorder()
	if _, ok := s.publicAccess(w, httptest.NewRequest("GET", "/streams/youtube/sabr", nil)); ok || w.Code != 401 {
		t.Fatalf("a visitor entered a closed instance: %v %d", ok, w.Code)
	}
}
