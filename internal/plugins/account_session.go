package plugins

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	sessionIdle    = 10 * time.Minute
	maxSessionJobs = 64
	accountLoad    = 5 * time.Second
)

type sessKey struct{ plugin, user string }

// job is one call queued for a session. in builds the request once the account is known.
type job struct {
	fn string
	in func(AccountRef) any
}

// session is one user's running link to one plugin: their account as the plugin sees it, and a queue so the plugin
// handles that user's events one at a time and in order. Only the newest playback state of each of their players
// waits in the queue; a state that was never delivered is out of date anyway.
type session struct {
	key      sessKey
	m        *Manager
	ctx      context.Context
	cancel   context.CancelFunc
	wake     chan struct{}
	mu       sync.Mutex
	playback []PlaybackEvent
	jobs     []job
	acctMu   sync.Mutex
	acct     *AccountRef
	deaf     pause
	res      resources
}

func (s *session) push(j job) {
	s.mu.Lock()
	if len(s.jobs) < maxSessionJobs {
		s.jobs = append(s.jobs, j)
	}
	s.mu.Unlock()
	s.signal()
}

func (s *session) setPlayback(ev PlaybackEvent) {
	s.mu.Lock()
	i := slices.IndexFunc(s.playback, func(w PlaybackEvent) bool { return w.Session == ev.Session })
	switch {
	case i >= 0:
		s.playback[i] = ev
	case len(s.playback) < maxSessionJobs:
		s.playback = append(s.playback, ev)
	}
	s.mu.Unlock()
	s.signal()
}

func (s *session) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *session) next() (job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.playback) > 0 {
		ev := s.playback[0]
		s.playback = s.playback[1:]
		return job{fn: FnPlayback, in: func(a AccountRef) any { return PlaybackRequest{Account: a, Event: ev} }}, true
	}
	if len(s.jobs) == 0 {
		return job{}, false
	}
	j := s.jobs[0]
	s.jobs = s.jobs[1:]
	return j, true
}

func (s *session) run() {
	idle := time.NewTimer(sessionIdle)
	defer idle.Stop()
	defer s.res.close()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-idle.C:
			if s.res.idle() {
				s.m.sessions.end(s.key, s)
				return
			}
			idle.Reset(sessionIdle)
		case <-s.wake:
			s.drain()
			idle.Reset(sessionIdle)
		}
	}
}

func (s *session) drain() {
	for s.ctx.Err() == nil {
		j, ok := s.next()
		if !ok {
			return
		}
		acct, ok := s.account()
		if !ok {
			s.m.sessions.end(s.key, s)
			return
		}
		p := s.m.ByID(s.key.plugin)
		if p == nil {
			s.m.sessions.end(s.key, s)
			return
		}
		p.runFor(s.ctx, j.fn, &accountCall{plugin: s.key.plugin, user: s.key.user, sess: s}, acct, j.in(acct))
	}
}

// account loads what the user gave the plugin the first time it is needed. A user who turned the plugin off since,
// or whose secrets no longer open, ends the session.
func (s *session) account() (AccountRef, bool) {
	s.acctMu.Lock()
	defer s.acctMu.Unlock()
	if s.acct != nil {
		return *s.acct, true
	}
	ctx, cancel := context.WithTimeout(s.ctx, accountLoad)
	defer cancel()
	row, err := s.m.st.account(ctx, s.key.user, s.key.plugin)
	if err != nil || row == nil {
		return AccountRef{}, false
	}
	secrets, err := s.m.vault.open(s.key.plugin, s.key.user, row.Sealed)
	if err != nil {
		s.m.log.Warn("plugin_account_secrets", "plugin", s.key.plugin, "err", err)
		return AccountRef{}, false
	}
	a := AccountRef{ID: s.m.vault.accountID(s.key.plugin, s.key.user), Settings: map[string]string{}, Secrets: secrets}
	for k, v := range row.Settings {
		switch t := v.(type) {
		case string:
			a.Settings[k] = t
		case bool:
			a.Settings[k] = strconv.FormatBool(t)
		}
	}
	s.acct = &a
	return a, true
}

// sessionTable holds the running sessions; a session ends when the user changes or removes what they gave the
// plugin, when the plugin goes, or after a quiet while.
type sessionTable struct {
	mu      sync.Mutex
	by      map[sessKey]*session
	m       *Manager
	sockets map[string]int
}

// socketOpened counts one more socket for the plugin, if it stays under the server-wide limit.
func (t *sessionTable) socketOpened(plugin string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sockets == nil {
		t.sockets = map[string]int{}
	}
	if t.sockets[plugin] >= maxSocketsPerPlugin {
		return false
	}
	t.sockets[plugin]++
	return true
}

func (t *sessionTable) openSockets(plugin string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sockets[plugin]
}

func (t *sessionTable) socketGone(plugin string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sockets[plugin] > 0 {
		t.sockets[plugin]--
	}
}

func (t *sessionTable) get(key sessKey) *session {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.by[key]; s != nil {
		return s
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{key: key, m: t.m, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
	s.res.init()
	t.by[key] = s
	go s.run()
	return s
}

// end stops one session; s, when given, only ends if it is still the one in the table.
func (t *sessionTable) end(key sessKey, s *session) {
	t.mu.Lock()
	cur := t.by[key]
	if cur == nil || s != nil && cur != s {
		t.mu.Unlock()
		return
	}
	delete(t.by, key)
	t.mu.Unlock()
	cur.cancel()
}

func (t *sessionTable) endWhere(match func(sessKey) bool) {
	t.mu.Lock()
	var gone []*session
	for k, s := range t.by {
		if match(k) {
			gone = append(gone, s)
			delete(t.by, k)
		}
	}
	t.mu.Unlock()
	for _, s := range gone {
		s.cancel()
	}
}

func (t *sessionTable) count(plugin string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for k := range t.by {
		if k.plugin == plugin {
			n++
		}
	}
	return n
}

// resources are the sockets and timers a plugin keeps for one user. They all go with the session.
type resources struct {
	mu       sync.Mutex
	timers   map[string]*time.Timer
	sockets  map[string]*socket
	failures int
	retryAt  time.Time
}

// backoff spaces the next open after the far end dropped a socket: the wait doubles while sockets keep dropping
// within a minute, up to 5 minutes, so a plugin that reopens at once cannot hammer a host. Called with mu held.
func (r *resources) backoff(now time.Time, opened int64) {
	if opened != 0 && now.Sub(time.UnixMilli(opened)) >= stableSocket {
		r.failures = 0
	} else {
		r.failures = min(r.failures+1, 10)
	}
	r.retryAt = now.Add(min(reopenBase<<max(r.failures-1, 0), reopenMax))
}

func (r *resources) init() {
	r.timers, r.sockets = map[string]*time.Timer{}, map[string]*socket{}
}

func (r *resources) idle() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.timers) == 0 && len(r.sockets) == 0
}

func (r *resources) close() {
	r.mu.Lock()
	timers, sockets := r.timers, r.sockets
	r.timers, r.sockets = map[string]*time.Timer{}, map[string]*socket{}
	r.mu.Unlock()
	for _, t := range timers {
		t.Stop()
	}
	for _, s := range sockets {
		s.close()
	}
}

// forgetAccount ends the user's session with the plugin: its sockets close and its timers stop.
func (m *Manager) forgetAccount(plugin, user string) {
	m.sessions.end(sessKey{plugin: plugin, user: user}, nil)
}

func (m *Manager) endPlugin(plugin string) {
	m.sessions.endWhere(func(k sessKey) bool { return k.plugin == plugin })
}
