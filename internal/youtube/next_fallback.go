package youtube

import (
	"net/http"
	"time"
)

// YouTube rates /next (comments, related videos) by address more tightly than the rest: since 2026-12-12 a busy exit
// gets 403 there for hours while search and playback still work.
const nextHold = 10 * time.Minute

// DirectExit names the server's own address as the fallback exit.
const DirectExit = "direct"

// SetNextFallback gives /next a second exit: a proxy, or DirectExit. Empty leaves the egress alone, so that a server
// behind a VPN never shows its own address without being told to.
func (c *Client) SetNextFallback(proxy string) {
	switch proxy {
	case "":
		return
	case DirectExit:
		proxy = ""
	}
	c.fallback = newHTTP(proxy)
}

// exits lists the ways out to try in order; the fallback goes first while the egress is refused.
func (c *Client) exits(endpoint string) []*http.Client {
	if endpoint != "next" || c.fallback == nil {
		return []*http.Client{c.http}
	}
	if time.Now().UnixMilli() < c.nextHeld.Load() {
		return []*http.Client{c.fallback, c.http}
	}
	return []*http.Client{c.http, c.fallback}
}

func (c *Client) refusedBy(hc *http.Client) {
	if hc == c.http {
		c.nextHeld.Store(time.Now().Add(nextHold).UnixMilli())
	}
}
