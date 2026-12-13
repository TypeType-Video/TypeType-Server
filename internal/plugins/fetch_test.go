package plugins

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/netguard"
)

// testFetcher sends api.example.org to the local test server and dials anything else through the real guard.
func testFetcher(ts *httptest.Server) *fetcher {
	f := newFetcher("")
	guarded := (&net.Dialer{Timeout: time.Second, Control: netguard.PublicOnly}).DialContext
	t := f.client.Transport.(*http.Transport)
	t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == "api.example.org:443" {
			return (&net.Dialer{}).DialContext(ctx, network, ts.Listener.Addr().String())
		}
		return guarded(ctx, network, addr)
	}
	return f
}

func TestFetchGuards(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Write([]byte("hello " + r.Header.Get("User-Agent")))
		case "/write":
			b, _ := io.ReadAll(r.Body)
			w.Write([]byte(r.Method + " " + string(b)))
		case "/to-other":
			http.Redirect(w, r, "https://evil.example.net/", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/big":
			w.Write([]byte(strings.Repeat("x", maxFetchBytes+1)))
		}
	}))
	defer ts.Close()
	f := testFetcher(ts)
	p := Policy{Fetch: []string{"api.example.org", "127.0.0.1"}}
	ctx := context.Background()
	if r := f.do(ctx, p, FetchRequest{URL: "https://api.example.org/ok"}); r.Error != nil || r.Body != "hello "+fetchUserAgent {
		t.Fatalf("ok = %+v", r)
	}
	cases := []struct{ url, method, code string }{
		{"http://api.example.org/ok", "", "bad_url"},
		{"https://api.example.org:8443/ok", "", "bad_url"},
		{"https://user:pw@api.example.org/ok", "", "bad_url"},
		{"https://evil.example.net/", "", "forbidden_host"},
		{"https://api.example.org/to-other", "", "forbidden_host"},
		{"https://api.example.org/loop", "", "too_many_redirects"},
		{"https://api.example.org/big", "", "too_large"},
		{"https://127.0.0.1/", "", "private_address"},
		{"https://api.example.org/ok", "DELETE", "bad_request"},
		{"https://api.example.org/ok", "PUT", "bad_request"},
		{"https://api.example.org/ok", "CONNECT", "bad_request"},
	}
	for _, c := range cases {
		r := f.do(ctx, p, FetchRequest{URL: c.url, Method: c.method})
		if r.Error == nil || r.Error.Code != c.code {
			t.Fatalf("%s %s = %+v, want %s", c.method, c.url, r.Error, c.code)
		}
	}
	for _, method := range []string{"PUT", "PATCH", "DELETE"} {
		r := f.send(ctx, p, FetchRequest{URL: "https://api.example.org/write", Method: method, Body: "x"}, true)
		if r.Error != nil || r.Body != method+" x" {
			t.Fatalf("%s for a user = %+v", method, r)
		}
	}
	if r := f.send(ctx, p, FetchRequest{URL: "https://api.example.org/ok", Method: "CONNECT"}, true); r.Error == nil {
		t.Fatal("CONNECT must stay refused")
	}
}

func TestFetchThroughProxyChecksTheTarget(t *testing.T) {
	f := newFetcher("http://proxy.invalid:8888")
	r := f.do(context.Background(), Policy{Fetch: []string{"localhost"}}, FetchRequest{URL: "https://localhost/"})
	if r.Error == nil || r.Error.Code != "private_address" {
		t.Fatalf("proxied private = %+v", r.Error)
	}
}

func TestPolicyCovers(t *testing.T) {
	old := Policy{Fetch: []string{"a.example.org"}, Media: []string{"m.example.org"}, URLs: []string{"a.example.org"}}
	if !old.Covers(Policy{Fetch: []string{"a.example.org"}}) {
		t.Fatal("subset should be covered")
	}
	if old.Covers(Policy{Fetch: []string{"b.example.org"}}) || old.Covers(Policy{AnyMedia: true}) {
		t.Fatal("new hosts must ask the admin again")
	}
	if !matchHost([]string{"*.example.org"}, "cdn.example.org.") || matchHost([]string{"*.example.org"}, "example.org") {
		t.Fatal("wildcard match")
	}
}

func TestBreakerOpensProbesAndQuarantines(t *testing.T) {
	b := newBreaker()
	now := time.Unix(1_000_000, 0)
	for range breakerFailures {
		if !b.allow(now) {
			t.Fatal("closed breaker refused a call")
		}
		b.done(now, true)
	}
	if b.allow(now) {
		t.Fatal("open breaker let a call through")
	}
	now = now.Add(breakerCooldown)
	if !b.allow(now) || b.allow(now) {
		t.Fatal("half open must let exactly one probe through")
	}
	b.done(now, false)
	if state, _ := b.snapshot(now); state != CircuitClosed {
		t.Fatalf("after a good probe: %s", state)
	}
	quarantined := false
	for i := 0; i < quarantineOpens*breakerFailures && !quarantined; i++ {
		if _, until := b.snapshot(now); !until.IsZero() {
			now = until
		}
		if b.allow(now) {
			quarantined = b.done(now, true)
		}
	}
	if state, _ := b.snapshot(now); !quarantined || state != CircuitQuarantine || b.allow(now.Add(24*time.Hour)) {
		t.Fatalf("expected quarantine, got %s", state)
	}
	b.reset()
	if !b.allow(now) {
		t.Fatal("reset must reopen the plugin")
	}
}

func TestCleanStripsMarkup(t *testing.T) {
	got := clean("<p>a &amp; b</p><script>x()</script><img src=x onerror=y>c\x00")
	if got != "a & b\nc" {
		t.Fatalf("clean = %q", got)
	}
}
