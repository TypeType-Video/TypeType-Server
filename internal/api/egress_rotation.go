package api

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// egressRotation is GluetunEgressRotation: YouTube rates each exit IP, so once it refuses the current one the egress
// moves to another VPN server through the gluetun control server, at most once per ten minutes since every viewer
// shares the exit. A new exit stays only when a token session minted on it is accepted; with named servers the
// rotation skips those refused within the hour and goes back to the last accepted one when none passes. Each move waits
// until YouTube answers through the new tunnel, and a tunnel that does not come back ends the rotation: restarting it
// again while it reconnects left the exit with no tunnel at all.
type egressRotation struct {
	s         *Server
	url, key  string
	servers   []string
	mu        sync.Mutex
	restUntil time.Time
	refused   map[string]time.Time
	unknown   map[string]bool
	current   string
	accepted  string
	accept    func(ctx context.Context, videoID string) bool
	forget    func()
	reaches   func(ctx context.Context) bool
	brisk     func(ctx context.Context) bool
	settle    time.Duration
	wait      time.Duration
	poll      time.Duration
}

func newEgressRotation(s *Server) *egressRotation {
	u, k := secretConfig("YOUTUBE_EGRESS_GLUETUN_URL"), secretConfig("YOUTUBE_EGRESS_GLUETUN_API_KEY")
	if u == "" || k == "" {
		return nil
	}
	var servers []string
	for _, n := range strings.Split(os.Getenv("YOUTUBE_EGRESS_GLUETUN_SERVERS"), ",") {
		if n = strings.TrimSpace(n); n != "" {
			servers = append(servers, n)
		}
	}
	e := &egressRotation{s: s, url: strings.TrimRight(u, "/"), key: k, servers: servers, refused: map[string]time.Time{}, unknown: map[string]bool{},
		settle: 3 * time.Second, wait: tunnelGiveUp, poll: 2 * time.Second}
	probe := exitProbe{s.Cfg.YoutubeProxyURL, "https://www.youtube.com"}
	e.reaches, e.brisk = probe.reaches, probe.brisk
	e.accept = func(ctx context.Context, videoID string) bool {
		return s.exitServes(ctx, "") && s.acceptance.hunt(ctx, "egress_moved", videoID, refusedAt{}, exitCandidates)
	}
	e.forget = func() { s.Sabr.Token().Forget() }
	return e
}

var gluetunHTTP = &http.Client{Timeout: 10 * time.Second}

func (e *egressRotation) put(ctx context.Context, path, body string) bool {
	req, _ := http.NewRequestWithContext(ctx, "PUT", e.url+path, strings.NewReader(body))
	req.Header.Set("X-API-Key", e.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := gluetunHTTP.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode/100 == 2
}

func (e *egressRotation) get(ctx context.Context, path string, into any) bool {
	req, _ := http.NewRequestWithContext(ctx, "GET", e.url+path, nil)
	req.Header.Set("X-API-Key", e.key)
	res, err := gluetunHTTP.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode/100 == 2 && json.NewDecoder(res.Body).Decode(into) == nil
}

// tunnelUp asks YouTube itself: gluetun looks its public IP up once, as the tunnel starts, and never again when that
// fails, so waiting for that IP kept a working exit closed to viewers for ten minutes.
func (e *egressRotation) tunnelUp(ctx context.Context) bool {
	var status struct {
		Status string `json:"status"`
	}
	return e.get(ctx, "/v1/vpn/status", &status) && status.Status == "running" && e.reaches(ctx)
}

// A tunnel can take more than 90 s to come back; giving up then left the exit down, so the rotation keeps polling
// gluetun until the tunnel is up, and only warns once it is slow.
const (
	tunnelSlow   = 90 * time.Second
	tunnelGiveUp = 10 * time.Minute
)

// exitCandidates is how many sessions are minted through a new exit before it counts as refused: the verdict sticks
// to the session, so the one minted on the previous exit says nothing about this one, and since 2026-12-03 YouTube
// accepts only about one new session in ten (#471).
const exitCandidates = 10

func (e *egressRotation) waitUp(ctx context.Context) bool {
	time.Sleep(e.settle)
	began := time.Now()
	warned := false
	for !e.tunnelUp(ctx) {
		waited := time.Since(began)
		if ctx.Err() != nil || waited > e.wait {
			return false
		}
		if !warned && waited > tunnelSlow {
			warned = true
			e.s.Log.Warn("youtube_egress tunnel slow", "waitedMs", waited.Milliseconds())
		}
		time.Sleep(e.poll)
	}
	return true
}

type moveResult int

const (
	moveRefused moveResult = iota
	moveDown
	moveUp
)

// move connects to a named server, or reconnects at random with an empty name, then waits for the tunnel.
func (e *egressRotation) move(ctx context.Context, server string) moveResult {
	var ok bool
	if server == "" {
		ok = e.put(ctx, "/v1/vpn/status", `{"status":"stopped"}`) && e.put(ctx, "/v1/vpn/status", `{"status":"running"}`)
	} else {
		ok = e.put(ctx, "/v1/vpn/settings", `{"provider":{"server_selection":{"names":["`+strings.ReplaceAll(server, `"`, "")+`"],"countries":[],"cities":[]}}}`)
	}
	if !ok {
		return moveRefused
	}
	if !e.waitUp(ctx) {
		return moveDown
	}
	e.forget()
	return moveUp
}

// rotationRest spaces the rotations: every viewer shares the exit. When no exit passed nobody plays anything, so the
// next try comes after refusedRest only.
const (
	rotationRest = 10 * time.Minute
	refusedRest  = 90 * time.Second
)

func (e *egressRotation) ready() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !time.Now().Before(e.restUntil)
}

// restore gives back the exit YouTube accepted before the server stopped; the first rotation tries it first.
func (e *egressRotation) restore(server string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.accepted == "" && slices.Contains(e.servers, server) {
		e.accepted = server
	}
}

func (e *egressRotation) lastAccepted() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.accepted
}

func (e *egressRotation) candidate() string {
	if a := e.accepted; a != "" && a != e.current && !e.unknown[a] && time.Since(e.refused[a]) >= time.Hour {
		return a
	}
	var known, others, fresh []string
	for _, n := range e.servers {
		if !e.unknown[n] {
			known = append(known, n)
		}
	}
	if len(known) == 0 {
		return ""
	}
	for _, n := range known {
		if n != e.current {
			others = append(others, n)
		}
	}
	if len(others) == 0 {
		others = known
	}
	for _, n := range others {
		if time.Since(e.refused[n]) >= time.Hour {
			fresh = append(fresh, n)
		}
	}
	if len(fresh) > 0 {
		return fresh[rand.IntN(len(fresh))]
	}
	best := others[0]
	for _, n := range others {
		if e.refused[n].Before(e.refused[best]) {
			best = n
		}
	}
	return best
}

func (e *egressRotation) rotate(ctx context.Context, reason, videoID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if time.Now().Before(e.restUntil) {
		return false
	}
	e.restUntil = time.Now().Add(rotationRest)
	if e.current != "" {
		e.refused[e.current] = time.Now()
	}
	for attempt := 1; attempt <= 3; attempt++ {
		server, moved := "", false
		for range e.servers {
			if server = e.candidate(); server == "" {
				break
			}
			r := e.move(ctx, server)
			if r == moveDown {
				e.s.Log.Warn("youtube_egress tunnel down", "reason", reason, "server", server)
				return false
			}
			if moved = r == moveUp; moved {
				break
			}
			e.s.Log.Warn("youtube_egress unknown server", "server", server)
			e.unknown[server] = true
		}
		if !moved {
			server = ""
			if r := e.move(ctx, ""); r != moveUp {
				e.s.Log.Warn("youtube_egress rotation failed", "reason", reason, "tunnel_down", r == moveDown)
				return false
			}
		}
		e.current = server
		slow := !e.brisk(ctx)
		ok := !slow && e.accept(ctx, videoID)
		e.s.Log.Warn("youtube_egress rotated", "reason", reason, "attempt", attempt, "server", server, "slow", slow, "accepted", ok)
		if ok {
			e.accepted = server
			return true
		}
		if server != "" {
			e.refused[server] = time.Now()
		}
	}
	if e.accepted != "" && e.accepted != e.current && e.move(ctx, e.accepted) == moveUp {
		e.current = e.accepted
		e.s.Log.Warn("youtube_egress returned", "server", e.accepted)
	}
	e.restUntil = time.Now().Add(refusedRest)
	return false
}
