package api

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"os"
	"testing"

	"typetype.dev/server/internal/auth"
	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

// TestAILabelsHideOnlyWhatTheAdminKeeps runs against the test database (TEST_DATABASE_URL): nothing is kept while
// the administrator has not turned labels on, lists hide labeled videos only for users who ask it, a removed label
// is dropped, and turning labels off deletes them all.
func TestAILabelsHideOnlyWhatTheAdminKeeps(t *testing.T) {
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
	s := &Server{DB: pool, Admin: store.NewAdmin(pool), Log: slog.New(slog.DiscardHandler),
		Auth: auth.NewService(pool, "ai-labels-test-secret", auth.SessionConfigFromEnv())}
	before, err := s.Admin.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Admin.Upsert(ctx, before) })
	user, err := s.Auth.Register(ctx, "ai-labels-"+contentPlaybackNonce()+"@test", "a password", "user")
	if err != nil {
		t.Fatal(err)
	}
	userID, _, err := s.Auth.Verify(ctx, user.Access)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, table := range []string{"settings", "sessions"} {
			pool.Exec(ctx, "DELETE FROM "+table+" WHERE user_id = $1", userID)
		}
		pool.Exec(ctx, "DELETE FROM users WHERE id = $1", userID)
	})
	setLabels := func(on bool) {
		st, _ := s.Admin.Get(ctx)
		st.AILabelsEnabled = on
		if _, err := s.Admin.Upsert(ctx, st); err != nil {
			t.Fatal(err)
		}
		if !on {
			if err := s.clearAILabels(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	id := "ai" + contentPlaybackNonce()[:9]
	labeled := youtube.VideoItem{URL: youtube.WatchURL(id)}
	other := youtube.VideoItem{URL: youtube.WatchURL("plain" + id)}
	stored := func() bool {
		var n int
		pool.QueryRow(ctx, "SELECT count(*) FROM youtube_ai_labels WHERE video_id = $1", id).Scan(&n)
		return n == 1
	}
	hides := func(v youtube.VideoItem) bool {
		f, err := s.listFilter(httptest.NewRequest("GET", "/", nil), userID)
		if err != nil {
			t.Fatal(err)
		}
		return f(v)
	}

	setLabels(false)
	s.observeAILabel(ctx, id, true)
	if stored() {
		t.Fatal("label kept while turned off")
	}
	setLabels(true)
	s.observeAILabel(ctx, id, true)
	if !stored() {
		t.Fatal("label not kept")
	}
	if hides(labeled) {
		t.Fatal("hidden although the user did not ask")
	}
	st := store.DefaultSettings()
	st.HideAILabeledVideos = true
	if _, err := store.UpsertSettings(ctx, pool, userID, st); err != nil {
		t.Fatal(err)
	}
	userMemos.invalidate()
	if !hides(labeled) || hides(other) {
		t.Fatalf("hides labeled %v, other %v", hides(labeled), hides(other))
	}
	s.observeAILabel(ctx, id, false)
	if stored() || hides(labeled) {
		t.Fatal("removed label still kept")
	}
	s.observeAILabel(ctx, id, true)
	setLabels(false)
	userMemos.invalidate()
	if stored() || hides(labeled) {
		t.Fatal("labels kept after turning them off")
	}
}
