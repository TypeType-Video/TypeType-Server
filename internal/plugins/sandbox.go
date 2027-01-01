package plugins

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"typetype.dev/server/internal/netguard"
)

// Sandbox runs one plugin linked to accounts for one test account outside a server: a real session with its
// sockets, timers and callbacks, and no database. A gateway stands a local plain WebSocket server in for an approved
// socket host, so an author can try the whole flow against a fake service.
type Sandbox struct {
	m   *Manager
	p   *Plugin
	key sessKey
}

// NewSandbox loads wasm with the settings an admin would set and opens a session for acct. trace hears every call
// the session makes, with secrets already taken out of the errors.
func NewSandbox(ctx context.Context, wasm []byte, settings map[string]any, acct AccountRef, gateways map[string]string,
	cacheDir string, log *slog.Logger, trace func(fn string, took time.Duration, err *Error)) (*Sandbox, error) {
	m := NewManager(nil, &MemoryKV{}, log, Options{CacheDir: cacheDir})
	m.on.Store(true)
	m.trace = trace
	if len(gateways) > 0 {
		m.rt.env.sockets = gatewayDialer(gateways)
	}
	p, err := Open(ctx, m.rt, wasm, settings)
	if err != nil {
		return nil, err
	}
	if !p.Manifest().ForAccounts() {
		p.Close()
		return nil, errors.New("the plugin does not run for users")
	}
	id := p.Ref().ID
	m.mu.Lock()
	m.byID[id] = p
	m.mu.Unlock()
	s := &Sandbox{m: m, p: p, key: sessKey{plugin: id, user: "test"}}
	m.links.set(id, s.key.user, accountPermissions)
	m.sessions.get(s.key).acct = &acct
	return s, nil
}

// Playback hands the session one event, as a user's app report would.
func (s *Sandbox) Playback(ev PlaybackEvent) {
	if ev.At == 0 {
		ev.At = time.Now().UnixMilli()
	}
	s.m.sessions.get(s.key).setPlayback(ev)
}

// History is what tt_history reads from now on, newest first.
func (s *Sandbox) History(items []HistoryItem) {
	s.m.history = func(_ context.Context, _ string, _ int64, after string, limit int) (HistoryPage, error) {
		from, _ := strconv.Atoi(after)
		from = min(max(from, 0), len(items))
		to := min(from+limit, len(items))
		page := HistoryPage{Items: append([]HistoryItem{}, items[from:to]...)}
		if to < len(items) {
			page.NextCursor = cursorOf(0, strconv.Itoa(to))
		}
		return page, nil
	}
}

// Hear hands the session a piece of sound and returns what the plugin wants silenced.
func (s *Sandbox) Hear(ctx context.Context, clip AudioClip, sound []byte) ([]Moment, error) {
	if !s.p.Manifest().Has(FnAudio) {
		return nil, errors.New("the plugin does not hear the sound")
	}
	return s.m.sessions.get(s.key).hear(ctx, s.p, clip, sound)
}

// Close ends the session, which closes its sockets and stops its timers, and frees the plugin.
func (s *Sandbox) Close() {
	s.m.sessions.end(s.key, nil)
	s.p.Close()
}

// gatewayDialer dials the gateway hosts in plain text at their local address, and every other host through the
// same guard as the server.
func gatewayDialer(gateways map[string]string) *dialer {
	d := newDialer("")
	guarded := &net.Dialer{Timeout: 5 * time.Second, Control: netguard.PublicOnly}
	t := d.client.Transport.(*http.Transport)
	t.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		if local, ok := gateways[host]; ok {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, local)
		}
		c, err := guarded.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		tc := tls.Client(c, &tls.Config{ServerName: host, NextProtos: []string{"http/1.1"}})
		if err := tc.HandshakeContext(ctx); err != nil {
			c.Close()
			return nil, err
		}
		return tc, nil
	}
	return d
}
