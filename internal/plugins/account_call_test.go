package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const witness = "witness-secret-7f3a91"

// leakTrap gathers everything the server keeps that a secret could slip into: its logs, the plugin cache and the
// plugin status admins read.
type leakTrap struct {
	mu   sync.Mutex
	logs bytes.Buffer
	kv   *MemoryKV
}

func (l *leakTrap) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.logs.Write(p)
}

func (l *leakTrap) check(t *testing.T, p *Plugin) {
	t.Helper()
	l.mu.Lock()
	logs := l.logs.String()
	l.mu.Unlock()
	status, _ := json.Marshal(p.Status())
	l.kv.mu.Lock()
	cache, _ := json.Marshal(l.kv.m)
	l.kv.mu.Unlock()
	for where, text := range map[string]string{"logs": logs, "status": string(status), "cache": string(cache)} {
		if strings.Contains(text, witness) {
			t.Fatalf("the secret reached the %s: %s", where, text)
		}
	}
}

func accountPlugin(t *testing.T) (*Plugin, *leakTrap) {
	t.Helper()
	trap := &leakTrap{kv: &MemoryKV{}}
	log := slog.New(slog.NewTextHandler(trap, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rt := NewRuntime(Limits{}, trap.kv, log, "", filepath.Join(fixtureDir, "cache"))
	mod, err := rt.Load(context.Background(), accountFixture(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mod.close(context.Background()) })
	return newPlugin(FirstServiceID, mod, trap.kv, log), trap
}

func play(p *Plugin, title string) (json.RawMessage, *Error) {
	acct := AccountRef{ID: "opaque", Settings: map[string]string{"name": "me"}, Secrets: map[string]string{"token": witness}}
	req := PlaybackRequest{Account: acct, Event: PlaybackEvent{State: StatePlaying, Title: title}}
	return p.runFor(context.Background(), FnPlayback, &accountCall{plugin: "dev.typetype.account", user: "user-1"}, acct, req)
}

func TestAccountCallKeepsTheSecretInsideThePlugin(t *testing.T) {
	p, trap := accountPlugin(t)
	out, err := play(p, "echo")
	if err != nil || !strings.Contains(string(out), witness) {
		t.Fatalf("the plugin must receive the secret: %s %v", out, err)
	}
	if _, err := play(p, "log"); err != nil {
		t.Fatal(err)
	}
	if out, _ := play(p, "kv"); string(out) != `{"kv":false}` {
		t.Fatalf("a cache write holding the secret must be refused: %s", out)
	}
	if out, _ := play(p, "kv-clean"); string(out) != `{"kv":true}` {
		t.Fatalf("a cache write without the secret is fine: %s", out)
	}
	for _, title := range []string{"fail", "panic"} {
		_, err := play(p, title)
		if err == nil || strings.Contains(err.Detail, witness) {
			t.Fatalf("%s: the error must not carry the secret: %v", title, err)
		}
	}
	trap.check(t, p)
	if !strings.Contains(trap.logs.String(), redacted) {
		t.Fatalf("a redacted failure should still be logged: %s", trap.logs.String())
	}
}
