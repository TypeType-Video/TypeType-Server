package plugins

import (
	"crypto/rand"
	"slices"
	"sync"
	"time"
)

const (
	// stopAfter matches the presence TTL: an app that stopped reporting for that long is no longer playing.
	stopAfter   = 2 * time.Minute
	sweepEvery  = 30 * time.Second
	resendEvery = time.Minute
	seekJump    = 10 * time.Second
)

// playerKey is one app of one user: a phone and a TV on the same account play apart.
type playerKey struct{ user, player string }

type lastPlay struct {
	ev   PlaybackEvent
	run  string
	seen time.Time
	sent time.Time
}

// playing remembers the last report of each player: one whose app vanished gets a stopped event, and progress
// reports that only say the video moved on as expected never reach the plugins. run names the player from its first
// report until it stops.
type playing struct {
	mu   sync.Mutex
	last map[playerKey]lastPlay
}

// note records a report and says whether plugins should hear of it: a new state, video or speed, a seek, or a
// reminder every minute.
func (p *playing) note(key playerKey, ev PlaybackEvent, now time.Time) (run string, send bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = map[playerKey]lastPlay{}
	}
	prev, ok := p.last[key]
	if ev.State == StateStopped {
		delete(p.last, key)
		return prev.run, true
	}
	if !ok {
		prev.run = rand.Text()
	}
	send = !ok || prev.ev.State != ev.State || prev.ev.VideoURL != ev.VideoURL || prev.ev.Speed != ev.Speed ||
		now.Sub(prev.sent) >= resendEvery || jumped(prev, ev, now)
	next := lastPlay{ev: ev, run: prev.run, seen: now, sent: prev.sent}
	if send {
		next.sent = now
	}
	p.last[key] = next
	return prev.run, send
}

func jumped(prev lastPlay, ev PlaybackEvent, now time.Time) bool {
	expected := prev.ev.PositionMs
	if prev.ev.State == StatePlaying {
		speed := prev.ev.Speed
		if speed <= 0 {
			speed = 1
		}
		expected += int64(float64(now.Sub(prev.seen).Milliseconds()) * speed)
	}
	return max(ev.PositionMs-expected, expected-ev.PositionMs) > seekJump.Milliseconds()
}

func (p *playing) stale(now time.Time) []playerKey {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []playerKey
	for key, last := range p.last {
		if now.Sub(last.seen) > stopAfter {
			out = append(out, key)
		}
	}
	return out
}

func (p *playing) forget(users []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key := range p.last {
		if slices.Contains(users, key.user) {
			delete(p.last, key)
		}
	}
}

// Playback hands what user plays now in one of their apps to every plugin they turned on and the admin allowed to
// receive it. It never waits on a plugin: each one gets the newest state in its own time.
func (m *Manager) Playback(user, player string, ev PlaybackEvent) {
	if m == nil || !m.On() {
		return
	}
	now := time.Now()
	if ev.At == 0 {
		ev.At = now.UnixMilli()
	}
	run, send := m.playing.note(playerKey{user, player}, ev, now)
	if !send {
		return
	}
	for _, p := range m.Active() {
		id := p.Manifest().ID
		if p.Policy().Grants(PermPlayback) && m.links.allows(id, user, PermPlayback) {
			p.usage.note(PermPlayback, false)
			if run != "" {
				ev.Session = m.vault.sessionID(id, run)
			}
			m.sessions.get(sessKey{plugin: id, user: user}).setPlayback(ev)
		}
	}
}

func (m *Manager) sweep(stop <-chan struct{}) {
	t := time.NewTicker(sweepEvery)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-t.C:
			for _, key := range m.playing.stale(now) {
				m.Playback(key.user, key.player, PlaybackEvent{State: StateStopped})
			}
		}
	}
}

// ForgetUsers drops what the server holds in memory for deleted users; their rows went with the account.
func (m *Manager) ForgetUsers(users []string) {
	if m == nil {
		return
	}
	gone := map[string]bool{}
	for _, u := range users {
		gone[u] = true
	}
	m.links.dropUsers(users)
	m.playing.forget(users)
	m.sessions.endWhere(func(k sessKey) bool { return gone[k.user] })
}
