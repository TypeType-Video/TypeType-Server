package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

const accountPluginID = "dev.typetype.account"

// greedyManager is accountManager with the plugin installed for real, then updated to the version that wants the
// history.
func greedyManager(t *testing.T, denied ...string) (*Manager, *MemoryKV) {
	t.Helper()
	m, kv := accountManager(t)
	ctx := context.Background()
	m.unregister(accountPluginID)
	clean := func() {
		for _, q := range []string{"DELETE FROM plugins WHERE id = $1", "DELETE FROM plugin_accounts WHERE plugin_id = $1"} {
			m.st.db.Exec(ctx, q, accountPluginID)
		}
	}
	clean()
	t.Cleanup(clean)
	first := Policy{Fetch: []string{"api.example.org"}, Sockets: []string{"gateway.example.org"}, Playback: true}
	if _, err := m.InstallLocal(ctx, accountFixture(t), &first); err != nil {
		t.Fatal(err)
	}
	turnOn(t, m, "before", nil)
	var ask *ApprovalError
	if _, err := m.InstallLocal(ctx, greedyFixture(t), nil); !errors.As(err, &ask) || !ask.Policy.History {
		t.Fatalf("an update that wants the history must ask the admin: %v", err)
	}
	ask.Policy.Denied = denied
	if _, err := m.InstallLocal(ctx, greedyFixture(t), &ask.Policy); err != nil {
		t.Fatal(err)
	}
	return m, kv
}

func turnOn(t *testing.T, m *Manager, user string, accept []string) {
	t.Helper()
	if err := m.SetAccount(context.Background(), user, accountPluginID, AccountChange{Acknowledged: true, Accept: accept}); err != nil {
		t.Fatal(err)
	}
}

// askHistory has the plugin read a page for user and returns what it got.
func askHistory(t *testing.T, m *Manager, kv *MemoryKV, user, cursor string) HistoryPage {
	t.Helper()
	kv.Set(context.Background(), "plugin:"+accountPluginID+":last", "", 0)
	m.Playback(user, "tv", PlaybackEvent{State: StatePlaying, Title: "history", ChannelName: cursor, VideoURL: time.Now().String()})
	raw, ok := strings.CutPrefix(lastEventWhenSet(kv), "history|")
	var page HistoryPage
	if !ok || json.Unmarshal([]byte(raw), &page) != nil {
		t.Fatalf("history answer: %q", raw)
	}
	return page
}

func code(p HistoryPage) string {
	if p.Error == nil {
		return ""
	}
	return p.Error.Code
}

func watch(t *testing.T, m *Manager, user string, at int64, title string) {
	t.Helper()
	_, err := m.st.db.Exec(context.Background(), `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, duration, progress, watched_at)
VALUES ($1, $2, $3, $4, '', 'Channel', 'https://example.org/c', 60, 12, $5)`, user+title, user, "https://example.org/"+title, title, at)
	if err != nil {
		t.Fatal(err)
	}
}

func forgetHistory(t *testing.T, m *Manager, users ...string) {
	t.Helper()
	clean := func() {
		m.st.db.Exec(context.Background(), "DELETE FROM history WHERE user_id = ANY($1)", users)
		m.st.db.Exec(context.Background(), "DELETE FROM settings WHERE user_id = ANY($1)", users)
	}
	clean()
	t.Cleanup(clean)
}

func TestAnUpdateGetsNothingMoreUntilTheUserAccepts(t *testing.T) {
	m, kv := greedyManager(t)
	forgetHistory(t, m, "before")
	watch(t, m, "before", 100, "a")
	if got := askHistory(t, m, kv, "before", ""); code(got) != "permission_denied" {
		t.Fatalf("the admin's yes is not the user's: %+v", got)
	}
	list, err := m.Accounts(context.Background(), "before")
	if err != nil || len(list) != 1 || !slices.Equal(list[0].Receives, []string{PermPlayback, PermHistory}) || !slices.Equal(list[0].Accepted, []string{PermPlayback}) {
		t.Fatalf("the profile must show what waits for the user: %+v %v", list, err)
	}
	if err := m.SetAccount(context.Background(), "before", accountPluginID, AccountChange{Accept: []string{PermPlayback, PermHistory, PermAudio, "root"}}); err != nil {
		t.Fatal(err)
	}
	if got := askHistory(t, m, kv, "before", ""); len(got.Items) != 1 || got.Items[0].Title != "a" || got.Items[0].ProgressMs != 12_000 || got.Items[0].DurationMs != 60_000 {
		t.Fatalf("history after the user accepted: %+v", got)
	}
	row, _ := m.st.account(context.Background(), "before", accountPluginID)
	if !slices.Equal(row.Accepted, []string{PermPlayback, PermHistory}) {
		t.Fatalf("a user cannot accept what the plugin does not ask: %v", row.Accepted)
	}
}

func TestTheAdminTakesAPermissionBackWhileThePluginRuns(t *testing.T) {
	m, kv := greedyManager(t, PermHistory)
	ctx := context.Background()
	forgetHistory(t, m, "curious")
	watch(t, m, "curious", 100, "a")
	turnOn(t, m, "curious", []string{PermPlayback, PermHistory})
	if got := askHistory(t, m, kv, "curious", ""); code(got) != "permission_denied" {
		t.Fatalf("refused at installation: %+v", got)
	}
	if err := m.SetDenied(ctx, accountPluginID, nil); err != nil {
		t.Fatal(err)
	}
	if got := askHistory(t, m, kv, "curious", ""); len(got.Items) != 1 {
		t.Fatalf("granted later: %+v", got)
	}
	if err := m.SetDenied(ctx, accountPluginID, []string{PermHistory, "nonsense"}); err != nil {
		t.Fatal(err)
	}
	if got := askHistory(t, m, kv, "curious", cursorOf(1<<40, "")); code(got) != "permission_denied" {
		t.Fatalf("taken back, even with a cursor: %+v", got)
	}
	installed, err := m.Installed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(installed, func(in Installed) bool { return in.ID == accountPluginID })
	u := installed[i].Status.Usage
	if u.Users != 2 || u.Permissions[PermHistory] != (PermissionUse{Calls: 3, Refused: 2}) || !slices.Equal(installed[i].Approved.Denied, []string{PermHistory}) {
		t.Fatalf("totals for the admin: %+v, denied %v", u, installed[i].Approved.Denied)
	}
	if err := m.SetDenied(ctx, accountPluginID, []string{PermPlayback, PermHistory}); err != nil {
		t.Fatal(err)
	}
	if err := m.SetAccount(ctx, "late", accountPluginID, AccountChange{Acknowledged: true}); !errors.Is(err, ErrNotForAccounts) {
		t.Fatalf("a plugin that may receive nothing cannot be turned on: %v", err)
	}
}

func TestHistoryPagesHoldWhileTheUserWatches(t *testing.T) {
	m, kv := greedyManager(t)
	ctx := context.Background()
	forgetHistory(t, m, "pages", "other")
	for i, title := range []string{"a", "b", "c", "d"} {
		watch(t, m, "pages", int64(100+i), title)
	}
	watch(t, m, "other", 50, "secret")
	turnOn(t, m, "pages", []string{PermPlayback, PermHistory})
	first := askHistory(t, m, kv, "pages", "")
	watch(t, m, "pages", 200, "new")
	m.st.db.Exec(ctx, "DELETE FROM history WHERE id = 'pagesb'")
	second := askHistory(t, m, kv, "pages", first.NextCursor)
	titles := ""
	for _, it := range append(first.Items, second.Items...) {
		titles += it.Title
	}
	if titles != "dca" || second.NextCursor != "" {
		t.Fatalf("pages gave %q, then cursor %q", titles, second.NextCursor)
	}
	if got := askHistory(t, m, kv, "pages", "bm90LWEtY3Vyc29y"); code(got) != "bad_request" {
		t.Fatalf("a made-up cursor: %+v", got)
	}
	if _, err := m.st.db.Exec(ctx, "INSERT INTO settings (user_id, disable_watch_history) VALUES ('pages', TRUE)"); err != nil {
		t.Fatal(err)
	}
	if got := askHistory(t, m, kv, "pages", ""); code(got) != "history_off" || len(got.Items) != 0 {
		t.Fatalf("history turned off by the user: %+v", got)
	}
}

func TestHistoryIsRateLimited(t *testing.T) {
	u := newUsage()
	now := time.Now()
	for i := range historyPerUserMin {
		if !u.allow(PermHistory, "a", now) {
			t.Fatalf("page %d refused", i)
		}
	}
	if u.allow(PermHistory, "a", now) || !u.allow(PermHistory, "b", now) || !u.allow(PermHistory, "a", now.Add(time.Minute)) {
		t.Fatal("the limit is for one user and one minute")
	}
}

func TestTwoDevicesAreTwoSessions(t *testing.T) {
	m, kv := accountManager(t)
	turnOn(t, m, "two", nil)
	get := func(key string) string {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if v, _, _ := kv.Get(context.Background(), "plugin:"+accountPluginID+":"+key); v != "" {
				return v
			}
		}
		t.Fatalf("no event %s", key)
		return ""
	}
	play := func(player, state, name string) string {
		m.Playback("two", player, PlaybackEvent{State: state, Title: "session", ChannelName: name})
		return get(state + "-" + name)
	}
	tv, phone := play("tv", StatePlaying, "tv"), play("phone", StatePlaying, "phone")
	if tv == phone || tv == "" || strings.Contains(tv+phone, "two") {
		t.Fatalf("sessions %q and %q", tv, phone)
	}
	if play("tv", StatePaused, "tv") != tv || play("tv", StateStopped, "tv") != tv {
		t.Fatal("a session keeps its name until it stops")
	}
	if play("tv", StatePlaying, "again") == tv {
		t.Fatal("playing again is a new session")
	}
	if m.vault.sessionID("a", "run") == m.vault.sessionID("b", "run") {
		t.Fatal("two plugins must not recognise the same session")
	}
}

func TestASuspendedUserReachesNoPlugin(t *testing.T) {
	m, kv := greedyManager(t)
	ctx := context.Background()
	const user = "suspended-user"
	forgetHistory(t, m, user)
	drop := func() { m.st.db.Exec(ctx, "DELETE FROM users WHERE id = $1", user) }
	drop()
	t.Cleanup(drop)
	if _, err := m.st.db.Exec(ctx, `INSERT INTO users (id, email, password_hash, name, role, created_at, updated_at)
VALUES ($1, 'suspended-plugin@test', 'x', 'x', 'user', 0, 0)`, user); err != nil {
		t.Fatal(err)
	}
	watch(t, m, user, 100, "a")
	turnOn(t, m, user, []string{PermPlayback, PermHistory})
	if got := askHistory(t, m, kv, user, ""); len(got.Items) != 1 {
		t.Fatalf("before: %+v", got)
	}
	suspend := func(on bool) {
		if _, err := m.st.db.Exec(ctx, "UPDATE users SET suspended = $2 WHERE id = $1", user, on); err != nil {
			t.Fatal(err)
		}
		m.SuspensionsChanged(ctx)
	}
	suspend(true)
	if m.links.allows(accountPluginID, user, PermPlayback) || m.links.allows(accountPluginID, user, PermHistory) {
		t.Fatal("a suspended user still reaches the plugin")
	}
	if by, err := m.st.accountLinks(ctx); err != nil || by[accountPluginID][user] != nil {
		t.Fatalf("a restart gives the suspended user back: %v %v", by, err)
	}
	suspend(false)
	if got := askHistory(t, m, kv, user, ""); len(got.Items) != 1 {
		t.Fatalf("after: %+v", got)
	}
}

func TestTheSandboxServesAGivenHistory(t *testing.T) {
	trace := make(chan string, 8)
	sb, err := NewSandbox(context.Background(), greedyFixture(t), nil, AccountRef{ID: "x"}, nil, t.TempDir(), quiet, func(fn string, _ time.Duration, err *Error) {
		if err != nil {
			fn += ": " + err.Detail
		}
		trace <- fn
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sb.Close()
	sb.History([]HistoryItem{{Title: "one"}, {Title: "two"}, {Title: "three"}})
	kv := sb.m.rt.env.kv
	read := func(cursor string) (page HistoryPage) {
		sb.Playback(PlaybackEvent{State: StatePlaying, Title: "history", ChannelName: cursor})
		if got := <-trace; got != FnPlayback {
			t.Fatal(got)
		}
		v, _, _ := kv.Get(context.Background(), "plugin:"+accountPluginID+":last")
		json.Unmarshal([]byte(strings.TrimPrefix(v, "history|")), &page)
		return page
	}
	first := read("")
	if second := read(first.NextCursor); len(first.Items) != 2 || len(second.Items) != 1 || second.Items[0].Title != "three" || second.NextCursor != "" {
		t.Fatalf("pages %+v then %+v", first, second)
	}
}
