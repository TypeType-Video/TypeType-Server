package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"typetype.dev/server/internal/cache"
	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/store"
)

func fakeReturnYoutubeDislike(t *testing.T, status int, body string) (string, *atomic.Int32) {
	t.Helper()
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/votes" || r.URL.Query().Get("videoId") == "" {
			t.Errorf("asked %s", r.URL)
		}
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &asked
}

func TestDislikeEstimateIsRead(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   int64
		fails  bool
	}{
		{http.StatusOK, `{"id":"labvideo001","likes":110966,"dislikes":18764}`, 18764, false},
		{http.StatusOK, `{"id":"labvideo001"}`, unknownDislikes, false},
		{http.StatusNotFound, `{}`, unknownDislikes, false},
		{http.StatusOK, `<html>`, unknownDislikes, true},
		{http.StatusBadGateway, ``, unknownDislikes, true},
	} {
		api, _ := fakeReturnYoutubeDislike(t, c.status, c.body)
		d := newReturnYoutubeDislike(nil, slog.New(slog.DiscardHandler))
		if n, err := d.fetch(context.Background(), api, "labvideo001"); n != c.want || (err != nil) != c.fails {
			t.Errorf("%d %q: got %d, %v", c.status, c.body, n, err)
		}
	}
}

// TestDislikesAreAskedOnlyWhenTurnedOn runs against the test database and cache (TEST_DATABASE_URL,
// TEST_DRAGONFLY_URL): off by default, then one request per video, and none after a refusal.
func TestDislikesAreAskedOnlyWhenTurnedOn(t *testing.T) {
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
	chosen, asked := fakeReturnYoutubeDislike(t, http.StatusOK, `{"dislikes":42}`)
	s := &Server{Admin: store.NewAdmin(pool), ryd: newReturnYoutubeDislike(c, slog.New(slog.DiscardHandler))}
	id := "t" + contentPlaybackNonce()

	off := store.DefaultAdminSettings()
	off.ReturnYoutubeDislikeURL = &chosen
	if _, err := s.Admin.Upsert(ctx, off); err != nil {
		t.Fatal(err)
	}
	if n := s.youtubeDislikes(ctx, id)(); n != unknownDislikes || asked.Load() != 0 {
		t.Fatalf("turned off: %d dislikes after %d requests", n, asked.Load())
	}

	on := off
	on.ReturnYoutubeDislikeEnabled = true
	if _, err := s.Admin.Upsert(ctx, on); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Admin.Upsert(ctx, store.DefaultAdminSettings()) })
	if st, err := store.NewAdmin(pool).Get(ctx); err != nil || !st.ReturnYoutubeDislikeEnabled || st.ReturnYoutubeDislikeURL == nil || *st.ReturnYoutubeDislikeURL != chosen {
		t.Fatalf("the settings were not saved: %v", err)
	}
	for range 2 {
		if n := s.youtubeDislikes(ctx, id)(); n != 42 {
			t.Fatalf("turned on: %d dislikes", n)
		}
	}
	if asked.Load() != 1 {
		t.Fatalf("%d requests for one video", asked.Load())
	}

	refusing, refused := fakeReturnYoutubeDislike(t, http.StatusTooManyRequests, "")
	on.ReturnYoutubeDislikeURL = &refusing
	if _, err := s.Admin.Upsert(ctx, on); err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{id + "a", id + "b"} {
		if n := s.youtubeDislikes(ctx, other)(); n != unknownDislikes {
			t.Fatalf("refused: %d dislikes", n)
		}
	}
	if refused.Load() != 1 {
		t.Fatalf("%d requests after a refusal", refused.Load())
	}
}
