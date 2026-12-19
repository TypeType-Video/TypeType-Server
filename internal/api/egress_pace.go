package api

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	paceWindow = time.Minute
	// lateEnough calls without an answer within paceWindow, and lateShare of all of them, make an exit suspect.
	lateEnough = 10
	lateShare  = 4
	// minPace is the slowest an exit may load the YouTube home page, in bytes per second: one 1080p video needs that
	// much. Servers on a slow line of their own must still find every exit fast enough.
	minPace = 500_000
	// paceSample is too little to time: YouTube answers a page that small when it refuses the exit.
	paceSample = 200_000
)

// exitPace notices an exit that answers but too slowly. On 2026-12-19 production sat for six hours behind a VPN
// server that let 60 KB/s through: YouTube refused nothing, so nothing asked for another exit.
type exitPace struct {
	mu          sync.Mutex
	since       time.Time
	calls, late int
	checking    bool
	suspect     func()
}

// answered counts one YouTube call and starts one check per window once too many went unanswered.
func (p *exitPace) answered(late bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now := time.Now(); now.Sub(p.since) > paceWindow {
		p.since, p.calls, p.late = now, 0, 0
	}
	p.calls++
	if late {
		p.late++
	}
	if p.checking || p.late < lateEnough || p.late*lateShare < p.calls {
		return
	}
	p.checking, p.since = true, time.Time{}
	go func() {
		p.suspect()
		p.mu.Lock()
		p.checking = false
		p.mu.Unlock()
	}()
}

// exitProbe asks YouTube through the exit over a new connection each time: a connection opened before the exit moved
// says nothing about the new one.
type exitProbe struct{ proxy, site string }

func (p exitProbe) get(ctx context.Context, target string) (*http.Response, func(), error) {
	tr := &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, DisableKeepAlives: true}
	if u, err := url.Parse(p.proxy); err == nil && p.proxy != "" {
		tr.Proxy = http.ProxyURL(u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, nil, err
	}
	res, err := tr.RoundTrip(req)
	return res, tr.CloseIdleConnections, err
}

// reaches reports whether YouTube answers through the exit.
func (p exitProbe) reaches(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, done, err := p.get(ctx, p.site+"/generate_204")
	if err != nil {
		return false
	}
	defer done()
	res.Body.Close()
	return res.StatusCode == http.StatusNoContent
}

// brisk reports whether the exit loads the YouTube home page at minPace.
func (p exitProbe) brisk(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	began := time.Now()
	res, done, err := p.get(ctx, p.site+"/")
	if err != nil {
		return false
	}
	defer done()
	defer res.Body.Close()
	n, err := io.Copy(io.Discard, res.Body)
	return fastEnough(n, time.Since(began), err == nil)
}

func fastEnough(n int64, took time.Duration, whole bool) bool {
	if whole && n < paceSample {
		return true
	}
	return whole && float64(n) >= minPace*took.Seconds()
}

// tooSlow moves the egress when its exit is slow twice in a row: one slow page may be a passing burst.
func (a *acceptance) tooSlow() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if a.rotation == nil || !a.rotation.ready() || a.rotation.brisk(ctx) || a.rotation.brisk(ctx) ||
		!a.running.CompareAndSwap(false, true) {
		return
	}
	defer a.running.Store(false)
	a.repairing.Store(true)
	defer a.repairing.Store(false)
	a.health.set(youtubeRecovering)
	a.mu.Lock()
	last := a.lastVideo
	a.mu.Unlock()
	if last == "" {
		last = referenceVideo
	}
	a.leave(ctx, "exit_slow", last)
}
