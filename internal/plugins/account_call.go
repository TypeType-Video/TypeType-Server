package plugins

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const (
	maxSocketFrame = 256 << 10
	// maxAccountInput lets a socket frame through to the plugin with its account around it.
	maxAccountInput = maxSocketFrame + 16<<10
	redacted        = "[secret]"
)

// accountCall is what the host knows of a call made for one user: whose it is, the session that holds their
// sockets and timers, and the secrets that must stay out of the logs, the cache and the errors.
type accountCall struct {
	plugin  string
	user    string
	sess    *session
	secrets []string
	// answerBy replaces the usual time of a call, check refuses an answer, piece is what a form
	// may send and clip where it is.
	answerBy time.Time
	check    func(json.RawMessage) error
	piece    Piece
	clip     AudioClip
}

// asking is ctx for what the plugin waits for: it ends while there is still time to answer.
func (a *accountCall) asking(ctx context.Context) (context.Context, context.CancelFunc) {
	if a == nil || a.answerBy.IsZero() {
		return ctx, func() {}
	}
	ctx, cancel := context.WithDeadline(ctx, a.answerBy)
	if a.piece.Now != nil {
		go func() {
			select {
			case <-a.piece.Now:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	return ctx, cancel
}

func (a *accountCall) note(perm string, refused bool) {
	if a.sess == nil {
		return
	}
	if p := a.sess.m.ByID(a.plugin); p != nil {
		p.usage.note(perm, refused)
	}
}

func (a *accountCall) mentions(s string) bool {
	for _, v := range a.secrets {
		if strings.Contains(s, v) {
			return true
		}
	}
	return false
}

func (a *accountCall) redact(s string) string {
	for _, v := range a.secrets {
		s = strings.ReplaceAll(s, v, redacted)
	}
	return s
}

// runFor calls fn for one user, behind the same breaker as every other call. The plugin only learns the opaque
// account id; failures are recorded under that id with the user's secrets taken out.
func (p *Plugin) runFor(ctx context.Context, fn string, a *accountCall, acct AccountRef, in any) (json.RawMessage, *Error) {
	m := p.module()
	now := time.Now()
	if !p.breaker.allow(now) {
		state, _ := p.breaker.snapshot(now)
		return nil, pluginErr(m.ref, fn, CodeDisabled, "breaker "+state)
	}
	for _, v := range acct.Secrets {
		if v != "" {
			a.secrets = append(a.secrets, v)
		}
	}
	st := &callState{m: m, account: a}
	var out json.RawMessage
	err := m.callWith(ctx, fn, in, &out, st)
	if err == nil && a.check != nil {
		if bad := a.check(out); bad != nil {
			err = pluginErr(m.ref, fn, CodeInvalidOutput, bad.Error())
		}
	}
	if err != nil {
		if err.Code == CodeTimeout && !a.answerBy.IsZero() {
			err.Source = SourceUpstream
		}
		err.Detail = st.account.redact(err.Detail)
	}
	took := time.Since(now)
	p.record(ctx, m, fn, acct.ID, took, err)
	if a.sess != nil && a.sess.m.trace != nil {
		a.sess.m.trace(fn, took, err)
	}
	return out, err
}

// PlaybackOnce sends one playback event for a test account, outside any session: sockets and timers are refused.
// The result comes back with the account's secrets taken out, as the server would record it.
func (p *Plugin) PlaybackOnce(ctx context.Context, acct AccountRef, ev PlaybackEvent) (json.RawMessage, *Error) {
	if !p.Manifest().ForAccounts() {
		return nil, pluginErr(p.Ref(), FnPlayback, CodeUnsupported, "the plugin does not receive playback")
	}
	a := &accountCall{plugin: p.Ref().ID, user: "test"}
	out, err := p.runFor(ctx, FnPlayback, a, acct, PlaybackRequest{Account: acct, Event: ev})
	return json.RawMessage(a.redact(string(out))), err
}
