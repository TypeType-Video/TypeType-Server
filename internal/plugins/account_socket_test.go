package plugins

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"typetype.dev/server/internal/netguard"
)

// gateway is a local WebSocket server standing in for gateway.example.org: it greets, expects the plugin to
// identify with the user's secret, answers ready, and reports what it saw.
type gateway struct {
	ts       *httptest.Server
	header   chan string
	identify chan string
	closed   chan struct{}
}

func newGateway(t *testing.T) *gateway {
	g := &gateway{header: make(chan string, 1), identify: make(chan string, 1), closed: make(chan struct{})}
	g.ts = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		g.header <- r.Header.Get("Authorization")
		ctx := context.Background()
		c.Write(ctx, websocket.MessageText, []byte("hello"))
		if _, b, err := c.Read(ctx); err == nil {
			g.identify <- string(b)
		}
		c.Write(ctx, websocket.MessageText, []byte("ready"))
		for {
			if _, _, err := c.Read(ctx); err != nil {
				close(g.closed)
				return
			}
		}
	}))
	t.Cleanup(g.ts.Close)
	return g
}

// testDialer sends gateway.example.org to the local gateway and dials anything else through the real guard.
func testDialer(ts *httptest.Server) *dialer {
	d := newDialer("")
	guarded := (&net.Dialer{Timeout: time.Second, Control: netguard.PublicOnly}).DialContext
	t := d.client.Transport.(*http.Transport)
	t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "gateway.example.org:443" {
			return (&net.Dialer{}).DialContext(ctx, network, ts.Listener.Addr().String())
		}
		return guarded(ctx, network, addr)
	}
	return d
}

func waitKV(kv *MemoryKV, key, want string) string {
	deadline := time.Now().Add(5 * time.Second)
	for {
		v, _, _ := kv.Get(context.Background(), "plugin:dev.typetype.account:"+key)
		if v == want || time.Now().After(deadline) {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSocketsReachOnlyApprovedHostsAndCloseWithTheUser(t *testing.T) {
	m, kv := accountManager(t)
	g := newGateway(t)
	m.rt.env.sockets = testDialer(g.ts)
	ctx := context.Background()
	token := witness
	if err := m.SetAccount(ctx, "user-sock", "dev.typetype.account", AccountChange{Acknowledged: true, Secrets: map[string]*string{"token": &token}}); err != nil {
		t.Fatal(err)
	}
	m.Playback("user-sock", "tv", PlaybackEvent{State: StatePlaying, VideoURL: "v1", Title: "socket"})
	if v := waitKV(kv, "last", "socket|ready"); v != "socket|ready" {
		t.Fatalf("the plugin never got ready: %q (open %q)", v, waitKV(kv, "open", "open|ok"))
	}
	if h, id := <-g.header, <-g.identify; h != witness || id != "identify:"+witness {
		t.Fatalf("the approved host should get what the plugin sends: %q %q", h, id)
	}
	m.Playback("user-sock", "tv", PlaybackEvent{State: StatePlaying, VideoURL: "v2", Title: "socket-evil"})
	if v := waitKV(kv, "open", "open|forbidden_host"); v != "open|forbidden_host" {
		t.Fatalf("a host outside network.sockets: %q", v)
	}
	if err := m.RemoveAccount(ctx, "user-sock", "dev.typetype.account"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-g.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("turning the plugin off must close the user's socket")
	}
	kv.mu.Lock()
	dump, _ := json.Marshal(kv.m)
	kv.mu.Unlock()
	if strings.Contains(string(dump), witness) {
		t.Fatalf("the secret reached the cache: %s", dump)
	}
	deadline := time.Now().Add(3 * time.Second)
	for m.sessions.openSockets("dev.typetype.account") != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("socket count after close: %d", m.sessions.openSockets("dev.typetype.account"))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSocketOutsideASessionIsRefused(t *testing.T) {
	st := &callState{}
	got := accountHost("tt_socket_open", refused, openSocket)(context.Background(), st, []byte(`{"id":"gw","url":"wss://gateway.example.org/"}`))
	if r, ok := got.(HostResult); !ok || r.Error == nil || r.Error.Code != "not_for_account" {
		t.Fatalf("got %+v", got)
	}
}
