package api

import (
	"context"
	"time"
)

// replace checks candidate sessions until YouTube accepts one, and only then promotes it: a session replaced without
// a check is most likely on hold too, and would drop the one still serving viewers (#471).
func (a *acceptance) replace(ctx context.Context, reason, last string, refused refusedAt) bool {
	return a.hunt(ctx, reason, last, refused, a.tries, false) == exitAccepted
}

// exitVerdict is what the sessions minted through an exit say of it.
type exitVerdict int

const (
	// exitOnHold plays videos, but accepted no session yet.
	exitOnHold exitVerdict = iota
	// exitDead is refused by the player itself, whatever the session.
	exitDead
	exitAccepted
)

// hunt checks up to tries candidates and promotes the first one YouTube accepts. A player that refuses even a session
// just minted refuses the exit: the other candidates would only be refused too, so the hunt ends there when another
// exit can be tried.
func (a *acceptance) hunt(ctx context.Context, reason, last string, refused refusedAt, tries int, canLeave bool) exitVerdict {
	for attempt := 1; attempt <= tries; attempt++ {
		g, err := a.candidate(ctx)
		ok := err == nil && a.passes(ctx, last, refused, g) && a.promote(ctx, g) == nil
		a.s.Log.Warn("youtube_session replaced", "reason", reason, "attempt", attempt, "generation", g, "accepted", ok)
		if ok {
			a.mu.Lock()
			a.checked = g
			a.mu.Unlock()
			return exitAccepted
		}
		if attempt == 1 && err == nil && !a.s.exitServes(ctx, "", g) {
			if canLeave {
				return exitDead
			}
			tries = min(tries, exitCandidates)
		}
		if attempt == tries {
			break
		}
		select {
		case <-ctx.Done():
			return exitOnHold
		case <-time.After(a.gap):
		}
	}
	return exitOnHold
}

// renewDue replaces a session still accepted whose identity nears YouTube's hourly player limit. When no candidate
// passes, the session stays and the next renewal waits dueRest; the token service renews by itself at the limit.
func (a *acceptance) renewDue(video string) {
	if time.Now().UnixMilli() < a.dueUntil.Load() || !a.running.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer a.running.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		if a.replace(ctx, "identity_due", video, refusedAt{}) {
			a.accepted()
			return
		}
		a.dueUntil.Store(time.Now().Add(dueRest).UnixMilli())
	}()
}

// replaceFor replaces the session refused to a download, or waits for the recovery already running.
func (a *acceptance) replaceFor(ctx context.Context, videoID string) {
	if !a.running.CompareAndSwap(false, true) {
		for a.running.Load() && ctx.Err() == nil {
			time.Sleep(time.Second)
		}
		return
	}
	defer a.running.Store(false)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
	defer cancel()
	a.replace(ctx, "sabr_download", videoID, refusedAt{})
}
