package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"typetype.dev/server/internal/auth"
	"typetype.dev/server/internal/db"
)

// TestRemovingAVideoRemovesItsViewings needs PostgreSQL (TEST_DATABASE_URL).
func TestRemovingAVideoRemovesItsViewings(t *testing.T) {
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
	s := &Server{DB: pool, Auth: auth.NewService(pool, "history-remove-test-secret", auth.SessionConfigFromEnv()), activity: newActivity()}
	rt := NewRouter()
	s.historyRoutes(rt)
	nonce := contentPlaybackNonce()
	tokens, owner := map[string]string{}, map[string]string{}
	for _, name := range []string{"one", "two"} {
		session, err := s.Auth.Register(ctx, name+"-"+nonce+"@test", "some password", name)
		if err != nil {
			t.Fatal(err)
		}
		id, ok, err := s.Auth.Verify(ctx, session.Access)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		tokens[name], owner[name] = session.Access, id
	}
	t.Cleanup(func() {
		pool.Exec(ctx, "DELETE FROM history WHERE user_id = ANY($1)", []string{owner["one"], owner["two"]})
		pool.Exec(ctx, "DELETE FROM users WHERE email LIKE '%-' || $1 || '@test'", nonce)
		pool.Exec(ctx, "DELETE FROM sessions WHERE user_id NOT IN (SELECT id FROM users)")
	})
	add := func(name, id, url string, at int) {
		if _, err := pool.Exec(ctx, `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, duration, progress, watched_at)
VALUES ($1, $2, $3, 't', '', '', '', 0, 0, $4)`, id+nonce, owner[name], url, at); err != nil {
			t.Fatal(err)
		}
	}
	remove := func(name, id, query string) int {
		r := httptest.NewRequest("DELETE", "/history/"+id+nonce+query, nil)
		r.Header.Set("Authorization", "Bearer "+tokens[name])
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w.Code
	}
	left := func(name string) string {
		var ids string
		if err := pool.QueryRow(ctx, "SELECT COALESCE(string_agg(id, ',' ORDER BY id), '') FROM history WHERE user_id = $1", owner[name]).Scan(&ids); err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(ids, nonce, "")
	}
	for i, id := range []string{"a1", "a2", "a3"} {
		add("one", id, "https://video/a", i)
	}
	add("one", "b1", "https://video/b", 9)
	add("two", "c1", "https://video/a", 1)

	if code := remove("two", "a3", ""); code != http.StatusNotFound {
		t.Fatalf("someone else's viewing: %d", code)
	}
	if code := remove("one", "a3", "?viewing=single"); code != http.StatusNoContent || left("one") != "a1,a2,b1" {
		t.Fatalf("one viewing: %d, left %s", code, left("one"))
	}
	if code := remove("one", "a2", ""); code != http.StatusNoContent || left("one") != "b1" {
		t.Fatalf("the video: %d, left %s", code, left("one"))
	}
	if code := remove("one", "a2", ""); code != http.StatusNotFound {
		t.Fatalf("already removed: %d", code)
	}
	if left("two") != "c1" {
		t.Fatalf("the other account lost its history: %s", left("two"))
	}
}
