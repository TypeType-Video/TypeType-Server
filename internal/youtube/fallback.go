package youtube

import (
	"net/http"
	"sync/atomic"
	"time"
)

// YouTube rates /next (comments, related videos) and /search by address more tightly than the rest: a busy exit gets
// 403 there for hours while playback still works, /next since 2026-12-12 and /search since 2026-12-23.
const exitHold = 10 * time.Minute

// DirectExit names the server's own address as the fallback exit.
const DirectExit = "direct"

// SetFallback gives /next and /search a second exit: a proxy, or DirectExit. Empty leaves the egress alone, so that a server
// behind a VPN never shows its own address without being told to.
func (c *Client) SetFallback(proxy string) {
	switch proxy {
	case "":
		return
	case DirectExit:
		proxy = ""
	}
	c.fallback = newHTTP(proxy)
}

// held is until when the egress counts as refused for an endpoint, nil for those that only ever use the egress.
func (c *Client) held(endpoint string) *atomic.Int64 {
	switch endpoint {
	case "next":
		return &c.nextHeld
	case "search":
		return &c.searchHeld
	}
	return nil
}

// exits lists the ways out to try in order; the fallback goes first while the egress is refused.
func (c *Client) exits(endpoint string) []*http.Client {
	held := c.held(endpoint)
	if held == nil || c.fallback == nil {
		return []*http.Client{c.http}
	}
	if time.Now().UnixMilli() < held.Load() {
		return []*http.Client{c.fallback, c.http}
	}
	return []*http.Client{c.http, c.fallback}
}

func (c *Client) refusedBy(hc *http.Client, endpoint string) {
	if held := c.held(endpoint); hc == c.http && held != nil {
		held.Store(time.Now().Add(exitHold).UnixMilli())
	}
}
