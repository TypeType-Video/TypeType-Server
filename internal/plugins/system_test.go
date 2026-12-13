package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"typetype.dev/server/internal/db"
)

// TestPluginsStayOffUntilTurnedOn runs against the test database (TEST_DATABASE_URL): a new server runs no plugin
// and fetches no catalog until an admin turns plugins on, and the switch survives a restart.
func TestPluginsStayOffUntilTurnedOn(t *testing.T) {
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
	const id = "dev.typetype.fixture"
	clean := func() {
		pool.Exec(ctx, "DELETE FROM plugin_system")
		pool.Exec(ctx, "DELETE FROM plugins WHERE id = $1", id)
	}
	clean()
	t.Cleanup(clean)
	start := func() *Manager {
		m := NewManager(pool, &MemoryKV{}, quiet, Options{CacheDir: filepath.Join(fixtureDir, "cache")})
		m.Start(ctx, "", "")
		<-m.Ready()
		return m
	}

	m := start()
	if m.On() {
		t.Fatal("a new server has plugins on")
	}
	if _, _, err := m.Catalog(ctx, ""); !errors.Is(err, ErrOff) {
		t.Fatalf("catalog while off: %v", err)
	}
	wasm := fixture(t, "good")
	if _, err := m.InstallLocal(ctx, wasm, nil); !errors.Is(err, ErrOff) {
		t.Fatalf("upload while off: %v", err)
	}

	if err := m.SetOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	var approval *ApprovalError
	if _, err := m.InstallLocal(ctx, wasm, nil); !errors.As(err, &approval) {
		t.Fatalf("upload without approval: %v", err)
	}
	if _, err := m.InstallLocal(ctx, wasm, &approval.Policy); err != nil || m.ByID(id) == nil {
		t.Fatalf("upload: %v", err)
	}

	if err := m.SetOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	if m.ByID(id) != nil || len(m.Active()) != 0 {
		t.Fatal("a plugin still runs after plugins were turned off")
	}
	if restarted := start(); restarted.On() || restarted.ByID(id) != nil {
		t.Fatal("plugins came back on after a restart")
	}

	if err := m.SetOn(ctx, true); err != nil || m.ByID(id) == nil {
		t.Fatalf("turning plugins on again did not load the installed plugin: %v", err)
	}
	if restarted := start(); !restarted.On() || restarted.ByID(id) == nil {
		t.Fatal("plugins were off after a restart while turned on")
	}
}

// lockPluginSystem keeps tests that turn plugins on or off, in any package, from running at the same time on the
// shared test database.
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
