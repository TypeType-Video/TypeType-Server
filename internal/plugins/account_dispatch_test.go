package plugins

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/db"
)

// accountManager runs against the test database (TEST_DATABASE_URL) with the account fixture in service, as if the
// admin had installed it and approved what it receives.
func accountManager(t *testing.T) (*Manager, *MemoryKV) {
	t.Helper()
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
	kv := &MemoryKV{}
	m := NewManager(pool, kv, quiet, Options{CacheDir: filepath.Join(fixtureDir, "manager"), SecretKey: testSecretKey, AccountKey: []byte("ids")})
	pool.Exec(ctx, "DELETE FROM plugin_accounts WHERE plugin_id = 'dev.typetype.account'")
	mod, err := m.rt.Load(ctx, accountFixture(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	m.on.Store(true)
	m.register(FirstServiceID+900, mod)
	t.Cleanup(func() { m.unregister(mod.ref.ID) })
	return m, kv
}

func lastEvent(kv *MemoryKV, want string) string {
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, _, _ := kv.Get(context.Background(), "plugin:dev.typetype.account:last")
		if v == want || time.Now().After(deadline) {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestPlaybackReachesOnlyUsersWhoTurnedThePluginOn(t *testing.T) {
	m, kv := accountManager(t)
	ctx := context.Background()
	m.Playback("user-off", "tv", PlaybackEvent{State: StatePlaying, Title: "record"})
	time.Sleep(200 * time.Millisecond)
	if v := lastEvent(kv, ""); v != "" {
		t.Fatalf("a user who never turned the plugin on reached it: %q", v)
	}
	if err := m.SetAccount(ctx, "user-on", "dev.typetype.account", AccountChange{Settings: map[string]any{"name": "me"}}); err != ErrNeedsWarning {
		t.Fatalf("turning a plugin on without the warning: %v", err)
	}
	token := witness
	change := AccountChange{Acknowledged: true, Settings: map[string]any{"name": "me"}, Secrets: map[string]*string{"token": &token}}
	if err := m.SetAccount(ctx, "user-on", "dev.typetype.account", change); err != nil {
		t.Fatal(err)
	}
	m.Playback("user-on", "tv", PlaybackEvent{State: StatePlaying, Title: "record"})
	seen := lastEventWhenSet(kv)
	parts := strings.Split(seen, "|")
	if len(parts) != 3 || parts[0] != StatePlaying || parts[2] != "me" || parts[1] == "" || strings.Contains(parts[1], "user-on") {
		t.Fatalf("event as the plugin saw it: %q", seen)
	}
	if err := m.RemoveAccount(ctx, "user-on", "dev.typetype.account"); err != nil {
		t.Fatal(err)
	}
	kv.Set(ctx, "plugin:dev.typetype.account:last", "", 0)
	m.Playback("user-on", "tv", PlaybackEvent{State: StatePaused, Title: "record"})
	time.Sleep(200 * time.Millisecond)
	if v := lastEvent(kv, ""); v != "" {
		t.Fatalf("a user who turned the plugin off still reached it: %q", v)
	}
	var sealed string
	err := m.st.db.QueryRow(ctx, "SELECT count(*)::text FROM plugin_accounts WHERE user_id = 'user-on'").Scan(&sealed)
	if err != nil || sealed != "0" {
		t.Fatalf("turning off must delete the row: %v %s", err, sealed)
	}
}

func lastEventWhenSet(kv *MemoryKV) string {
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, _, _ := kv.Get(context.Background(), "plugin:dev.typetype.account:last")
		if v != "" || time.Now().After(deadline) {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSecretsAreSealedInTheDatabase(t *testing.T) {
	m, _ := accountManager(t)
	ctx := context.Background()
	token := witness
	change := AccountChange{Acknowledged: true, Secrets: map[string]*string{"token": &token}}
	if err := m.SetAccount(ctx, "user-sealed", "dev.typetype.account", change); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.RemoveAccount(ctx, "user-sealed", "dev.typetype.account") })
	var row string
	m.st.db.QueryRow(ctx, "SELECT settings::text || secrets FROM plugin_accounts WHERE user_id = 'user-sealed'").Scan(&row)
	if row == "" || strings.Contains(row, witness) {
		t.Fatalf("stored row: %q", row)
	}
	list, err := m.Accounts(ctx, "user-sealed")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("a plugin with no installed record is not listed: %+v", list)
	}
}

func TestStaleUsersGetStopped(t *testing.T) {
	p := &playing{}
	now := time.Now()
	p.note(playerKey{"a", ""}, PlaybackEvent{State: StatePlaying}, now.Add(-3*time.Minute))
	p.note(playerKey{"b", ""}, PlaybackEvent{State: StatePlaying}, now)
	p.note(playerKey{"c", ""}, PlaybackEvent{State: StatePlaying}, now.Add(-3*time.Minute))
	p.note(playerKey{"c", ""}, PlaybackEvent{State: StateStopped}, now)
	if got := p.stale(now); len(got) != 1 || got[0].user != "a" {
		t.Fatalf("stale: %v", got)
	}
}

func TestTimersCallThePluginBackForTheUser(t *testing.T) {
	m, kv := accountManager(t)
	ctx := context.Background()
	if err := m.SetAccount(ctx, "user-timer", "dev.typetype.account", AccountChange{Acknowledged: true, Settings: map[string]any{"name": "tic"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.RemoveAccount(ctx, "user-timer", "dev.typetype.account") })
	m.Playback("user-timer", "tv", PlaybackEvent{State: StatePlaying, Title: "timer"})
	if v := lastEvent(kv, "timer|beat|tic"); v != "timer|beat|tic" {
		t.Fatalf("timer: %q", v)
	}
	p := m.ByID("dev.typetype.account")
	out, err := p.runFor(ctx, FnPlayback, &accountCall{plugin: "dev.typetype.account", user: "x"}, AccountRef{}, PlaybackRequest{Event: PlaybackEvent{Title: "timer"}})
	if err != nil || !strings.Contains(string(out), "no_session") {
		t.Fatalf("a timer outside a session must be refused: %s %v", out, err)
	}
}

func TestOnlyChangesReachThePlugins(t *testing.T) {
	p := &playing{}
	at := time.Now()
	ev := PlaybackEvent{State: StatePlaying, VideoURL: "v1", PositionMs: 0}
	steps := []struct {
		after time.Duration
		ev    PlaybackEvent
		send  bool
	}{
		{0, ev, true},
		{15 * time.Second, PlaybackEvent{State: StatePlaying, VideoURL: "v1", PositionMs: 15_000}, false},
		{30 * time.Second, PlaybackEvent{State: StatePlaying, VideoURL: "v1", PositionMs: 90_000}, true},
		{35 * time.Second, PlaybackEvent{State: StatePaused, VideoURL: "v1", PositionMs: 95_000}, true},
		{50 * time.Second, PlaybackEvent{State: StatePaused, VideoURL: "v1", PositionMs: 95_000}, false},
		{55 * time.Second, PlaybackEvent{State: StatePaused, VideoURL: "v2", PositionMs: 0}, true},
		{2 * time.Minute, PlaybackEvent{State: StatePaused, VideoURL: "v2", PositionMs: 0}, true},
		{2*time.Minute + time.Second, PlaybackEvent{State: StatePaused, VideoURL: "v2", PositionMs: 0, Speed: 2}, true},
		{2*time.Minute + 2*time.Second, PlaybackEvent{State: StateStopped}, true},
	}
	for i, s := range steps {
		if _, got := p.note(playerKey{"u", ""}, s.ev, at.Add(s.after)); got != s.send {
			t.Fatalf("step %d: send %v, want %v", i, got, s.send)
		}
	}
}

func TestDroppedSocketsWaitLongerBeforeReopening(t *testing.T) {
	var r resources
	now := time.Now()
	waits := []time.Duration{}
	for range 10 {
		r.backoff(now, now.UnixMilli())
		waits = append(waits, r.retryAt.Sub(now))
	}
	want := []time.Duration{1, 2, 4, 8, 16, 32, 64, 128, 256, 300}
	for i, w := range want {
		if waits[i] != w*time.Second {
			t.Fatalf("drop %d waits %s, want %s", i+1, waits[i], w*time.Second)
		}
	}
	r.backoff(now, now.Add(-2*time.Minute).UnixMilli())
	if r.failures != 0 || r.retryAt.Sub(now) != time.Second {
		t.Fatalf("a socket that held a minute resets the wait: %d %s", r.failures, r.retryAt.Sub(now))
	}
}
