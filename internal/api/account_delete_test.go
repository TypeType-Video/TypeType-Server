package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"typetype.dev/server/internal/auth"
	"typetype.dev/server/internal/db"
)

// TestDeleteAccountRoute runs against the test database (TEST_DATABASE_URL): the password confirms the deletion, the
// access token stops working at once, and the last administrator cannot delete itself.
func TestDeleteAccountRoute(t *testing.T) {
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
	lockAdminTests(t, pool)
	var admins int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM users WHERE role = 'admin'").Scan(&admins); err != nil || admins > 0 {
		t.Skip("the test database already has an administrator")
	}
	s := testCacheServer(t)
	s.DB, s.Auth, s.activity = pool, auth.NewService(pool, "account-delete-test-secret", auth.SessionConfigFromEnv()), newActivity()
	s.recs = newRecPools(s)
	rt := NewRouter()
	s.accountDeleteRoutes(rt)
	nonce := contentPlaybackNonce()
	admin, err := s.Auth.Register(ctx, "admin-"+nonce+"@test", "first password", "admin")
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.Auth.Register(ctx, "user-"+nonce+"@test", "second password", "user")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, "DELETE FROM users WHERE email LIKE '%-' || $1 || '@test'", nonce)
		pool.Exec(ctx, "DELETE FROM sessions WHERE user_id NOT IN (SELECT id FROM users)")
		pool.Exec(ctx, "DELETE FROM profile_accounts WHERE owner_user_id NOT IN (SELECT id FROM users)")
	})
	del := func(token, body string) int {
		r := httptest.NewRequest("DELETE", "/account", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		return w.Code
	}
	if code := del(user.Access, `{"currentPassword":"wrong"}`); code != http.StatusForbidden {
		t.Fatalf("wrong password: %d", code)
	}
	if code := del(admin.Access, `{"currentPassword":"first password"}`); code != http.StatusConflict {
		t.Fatalf("last administrator: %d", code)
	}
	if code := del(user.Access, `{"currentPassword":"second password"}`); code != http.StatusNoContent {
		t.Fatalf("deletion: %d", code)
	}
	if _, ok, _ := s.Auth.Verify(ctx, user.Access); ok {
		t.Fatal("the access token still works after the deletion")
	}
	var left int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM users WHERE email = $1", "user-"+nonce+"@test").Scan(&left); err != nil || left != 0 {
		t.Fatalf("user rows left: %d, %v", left, err)
	}
}

// lockAdminTests serializes the tests that count administrators across test packages: go test runs packages in
// parallel against one database. The same lock id is taken in internal/auth.
func lockAdminTests(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(7310421)"); err != nil {
		conn.Release()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Exec(context.Background(), "SELECT pg_advisory_unlock(7310421)")
		conn.Release()
	})
}
