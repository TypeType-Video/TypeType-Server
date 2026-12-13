package plugins

import (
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

type lastPlay struct {
	ev   PlaybackEvent
	seen time.Time
	sent time.Time
}

// playing remembers each user's last report: a user whose app vanished gets a stopped event, and progress reports
// that only say the video moved on as expected never reach the plugins.
type playing struct {
	mu   sync.Mutex
	last map[string]lastPlay
}

// note records a report and says whether plugins should hear of it: a new state or video, a seek, or a reminder
// every minute.
func (p *playing) note(user string, ev PlaybackEvent, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = map[string]lastPlay{}
	}
	prev, ok := p.last[user]
	if ev.State == StateStopped {
		delete(p.last, user)
		return true
	}
	send := !ok || prev.ev.State != ev.State || prev.ev.VideoURL != ev.VideoURL || now.Sub(prev.sent) >= resendEvery ||
		jumped(prev, ev, now)
	next := lastPlay{ev: ev, seen: now, sent: prev.sent}
	if send {
		next.sent = now
	}
	p.last[user] = next
	return send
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

func (p *playing) stale(now time.Time) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for u, last := range p.last {
		if now.Sub(last.seen) > stopAfter {
			out = append(out, u)
			delete(p.last, u)
		}
	}
	return out
}

func (p *playing) forget(users []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, u := range users {
		delete(p.last, u)
	}
}

// Playback hands what user plays now to every plugin they turned on and the admin allowed to receive it. It never
// waits on a plugin: each one gets the newest state in its own time.
func (m *Manager) Playback(user string, ev PlaybackEvent) {
	if m == nil || !m.On() {
		return
	}
	now := time.Now()
	if ev.At == 0 {
		ev.At = now.UnixMilli()
	}
	if !m.playing.note(user, ev, now) {
		return
	}
	for _, p := range m.Active() {
		id := p.Manifest().ID
		if p.Manifest().ForAccounts() && p.Policy().Playback && m.links.has(id, user) {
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
			for _, u := range m.playing.stale(now) {
				m.Playback(u, PlaybackEvent{State: StateStopped})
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
