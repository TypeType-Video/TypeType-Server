package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"typetype.dev/server/internal/auth"
	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/plugins"
)

const accountWitness = "witness-secret-route-51c2"

func accountPluginWasm(t *testing.T) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "account.wasm")
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-buildvcs=false", "-buildmode=c-shared", "-o", out, ".")
	cmd.Dir = filepath.Join("..", "plugins", "testdata", "account")
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build account plugin: %v: %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestAccountPluginRoutes runs against the test database (TEST_DATABASE_URL): the admin approves what the plugin
// receives, a user turns it on behind the warning, and no answer ever carries the secret back.
func TestAccountPluginRoutes(t *testing.T) {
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
	lockPluginSystem(t, pool)
	const id = "dev.typetype.account"
	clean := func() {
		pool.Exec(ctx, "DELETE FROM plugin_system")
		pool.Exec(ctx, "DELETE FROM plugins WHERE id = $1", id)
		pool.Exec(ctx, "DELETE FROM plugin_accounts WHERE plugin_id = $1", id)
	}
	clean()
	t.Cleanup(clean)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := plugins.NewManager(pool, &plugins.MemoryKV{}, log, plugins.Options{CacheDir: t.TempDir(),
		SecretKey: "route-test-key-of-at-least-32-chars", AccountKey: []byte("ids")})
	if err := m.SetOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	wasm := accountPluginWasm(t)
	_, err = m.InstallLocal(ctx, wasm, nil)
	var approval *plugins.ApprovalError
	if !errors.As(err, &approval) || !approval.Policy.Playback || len(approval.Policy.Sockets) != 1 {
		t.Fatalf("the admin must be asked to approve playback and sockets: %v", err)
	}
	if _, err := m.InstallLocal(ctx, wasm, &approval.Policy); err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: pool, Auth: auth.NewService(pool, "account-plugin-test-secret", auth.SessionConfigFromEnv()), activity: newActivity(), plugins: m}
	rt := NewRouter()
	s.accountPluginRoutes(rt)
	user, err := s.Auth.Register(ctx, "plugin-user-"+contentPlaybackNonce()+"@test", "a password", "user")
	if err != nil {
		t.Fatal(err)
	}
	userID, _, err := s.Auth.Verify(ctx, user.Access)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Exec(ctx, "DELETE FROM sessions WHERE user_id = $1", userID)
		pool.Exec(ctx, "DELETE FROM users WHERE id = $1", userID)
	})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+user.Access)
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), accountWitness) {
			t.Fatalf("%s %s answered with the secret: %s", method, path, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s may be cached", method, path)
		}
		return w
	}
	put := `{"settings":{"name":"me"},"secrets":{"token":"` + accountWitness + `"}}`
	if w := call("PUT", "/plugins/account/"+id, put); w.Code != http.StatusConflict {
		t.Fatalf("turning on without the warning: %d %s", w.Code, w.Body)
	}
	if w := call("PUT", "/plugins/account/"+id, strings.Replace(put, "{", `{"acknowledged":true,`, 1)); w.Code != http.StatusNoContent {
		t.Fatalf("turning on: %d %s", w.Code, w.Body)
	}
	if w := call("PUT", "/plugins/account/"+id, `{"settings":{"token":"x"}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a secret sent as a setting: %d %s", w.Code, w.Body)
	}
	var list []plugins.AccountPlugin
	w := call("GET", "/plugins/account", "")
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 {
		t.Fatalf("list: %s %v", w.Body, err)
	}
	if a := list[0]; !a.Enabled || !a.SecretsSet["token"] || a.Values["name"] != "me" || len(a.Sockets) != 1 {
		t.Fatalf("listed: %+v", a)
	}
	if w := call("DELETE", "/plugins/account/"+id, ""); w.Code != http.StatusNoContent {
		t.Fatalf("turning off: %d", w.Code)
	}
	var rows int
	pool.QueryRow(ctx, "SELECT count(*) FROM plugin_accounts WHERE user_id = $1", userID).Scan(&rows)
	if rows != 0 {
		t.Fatalf("turning off left %d rows", rows)
	}
	if w := call("PUT", "/plugins/account/dev.typetype.missing", `{"acknowledged":true}`); w.Code != http.StatusNotFound {
		t.Fatalf("an unknown plugin: %d", w.Code)
	}
}

// lockPluginSystem is the plugins package lock of the same name: tests that turn plugins on or off take it, whatever
// their package, so they never meet on the shared test database.
func lockPluginSystem(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(7310422)"); err != nil {
		conn.Release()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		conn.Exec(context.Background(), "SELECT pg_advisory_unlock(7310422)")
		conn.Release()
	})
}

func TestPlaybackEventFromReports(t *testing.T) {
	duration, live, speed, channel := int64(0), true, 1.5, " https://www.twitch.tv/someone "
	np := &nowPlaying{VideoURL: "https://www.twitch.tv/someone", Title: strings.Repeat("t", 400), DurationMs: &duration, Paused: true}
	ev := playbackEvent("progress", np, &activityRequest{IsLive: &live, PlaybackSpeed: &speed, ChannelURL: &channel})
	if ev.State != plugins.StatePaused || !ev.IsLive || ev.Speed != 1.5 || ev.DurationMs != 0 || len(ev.Title) != 300 ||
		ev.ChannelURL != "https://www.twitch.tv/someone" {
		t.Fatalf("event %+v", ev)
	}
	if ev := playbackEvent("stop", np, &activityRequest{}); ev.State != plugins.StateStopped || ev.VideoURL != "" {
		t.Fatalf("a stop carries no video: %+v", ev)
	}
}
