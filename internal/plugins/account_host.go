package plugins

import (
	"context"
	"encoding/json"
	"regexp"
	"time"
)

const (
	maxTimers     = 8
	minTimerDelay = time.Second
	maxTimerDelay = 15 * time.Minute
)

var handleRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)

func refused(code, detail string) HostResult {
	return HostResult{Error: &PluginReport{Code: code, Detail: detail}}
}

// accountHost wraps a host function that only works while the plugin runs for a user; no makes its refusals.
func accountHost[T, R any](name string, no func(code, detail string) R, fn func(ctx context.Context, s *callState, sess *session, req T) R) func(context.Context, *callState, []byte) any {
	return func(ctx context.Context, s *callState, in []byte) any {
		if s.account == nil {
			return no("not_for_account", name+" only works while the plugin runs for a user")
		}
		if s.account.sess == nil {
			return no("no_session", name+" needs the session a server keeps for each user")
		}
		var req T
		if json.Unmarshal(in, &req) != nil {
			return no("bad_request", "malformed "+name+" request")
		}
		return fn(ctx, s, s.account.sess, req)
	}
}

func setTimer(_ context.Context, _ *callState, sess *session, req TimerSet) HostResult {
	delay := time.Duration(req.DelayMs) * time.Millisecond
	switch {
	case !handleRe.MatchString(req.ID):
		return refused("bad_request", "a timer id is 1 to 40 letters, digits, dots, dashes or underscores")
	case delay < minTimerDelay || delay > maxTimerDelay:
		return refused("bad_request", "a timer fires after 1 second to 15 minutes")
	}
	r := &sess.res
	r.mu.Lock()
	defer r.mu.Unlock()
	if old := r.timers[req.ID]; old != nil {
		old.Stop()
	} else if len(r.timers) >= maxTimers {
		return refused("too_many_timers", "at most 8 timers per user")
	}
	id := req.ID
	var t *time.Timer
	t = time.AfterFunc(delay, func() {
		r.mu.Lock()
		if r.timers[id] != t {
			r.mu.Unlock()
			return
		}
		delete(r.timers, id)
		r.mu.Unlock()
		sess.push(job{fn: FnTimer, in: func(a AccountRef) any { return TimerRequest{Account: a, Timer: id} }})
	})
	r.timers[id] = t
	return HostResult{Ok: true}
}

func clearTimer(_ context.Context, _ *callState, sess *session, req Handle) HostResult {
	r := &sess.res
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.timers[req.ID]; t != nil {
		t.Stop()
		delete(r.timers, req.ID)
	}
	return HostResult{Ok: true}
}

func accountHostFunctions() map[string]func(context.Context, *callState, []byte) any {
	return map[string]func(context.Context, *callState, []byte) any{
		"tt_socket_open":  accountHost("tt_socket_open", refused, openSocket),
		"tt_socket_send":  accountHost("tt_socket_send", refused, sendSocket),
		"tt_socket_close": accountHost("tt_socket_close", refused, closeSocket),
		"tt_timer_set":    accountHost("tt_timer_set", refused, setTimer),
		"tt_timer_clear":  accountHost("tt_timer_clear", refused, clearTimer),
		"tt_history":      accountHost("tt_history", noHistory, readHistory),
		"tt_captions":     accountHost("tt_captions", noCaptions, readCaptions),
	}
}
