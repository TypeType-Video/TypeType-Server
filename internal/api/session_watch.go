package api

import (
	"context"
	"time"
)

const (
	// referenceVideo is Big Buck Bunny, a free film playable everywhere: it tells the exit from the video when no
	// other video can.
	referenceVideo = "aqz-KE-bpKQ"
	startupPoll    = 5 * time.Second
	startupWatch   = 3 * time.Minute
	blockedProbe   = 2 * time.Minute
)

// watch restores and saves the last video and exit even when checks are off. By default it checks the exit
// at startup so a refusal can be repaired before the first viewer needs it, then looks once a minute.
func (a *acceptance) watch() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	video, exit := a.memory.load(ctx)
	cancel()
	a.mu.Lock()
	if a.lastVideo == "" {
		a.lastVideo = video
	}
	a.mu.Unlock()
	if a.rotation != nil {
		a.rotation.restore(exit)
	}
	if a.s.Cfg.YoutubeChecks {
		for began := time.Now(); time.Since(began) < startupWatch && !a.hasChecked(); time.Sleep(startupPoll) {
			a.watchOnce()
		}
	}
	for range time.Tick(time.Minute) {
		a.watchOnce()
		a.remember()
	}
}

func (a *acceptance) hasChecked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.checked != ""
}

func (a *acceptance) remember() {
	if a.running.Load() {
		return
	}
	a.mu.Lock()
	video := a.lastVideo
	a.mu.Unlock()
	exit := ""
	if a.rotation != nil {
		exit = a.rotation.lastAccepted()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.memory.save(ctx, video, exit); err != nil {
		a.s.Log.Warn("youtube_exit not saved", "err", err)
	}
}

// watchOnce checks a token session the first time it is seen, with the last video played, and starts a renewal
// when the token service says its identity nears the hourly player limit. While YouTube refuses this server the session
// is checked again now and then, and another exit is tried when the refusal did not end by itself.
func (a *acceptance) watchOnce() {
	if !a.s.Cfg.YoutubeChecks {
		return
	}
	a.mu.Lock()
	video, checked, probedAt := a.lastVideo, a.checked, a.probedAt
	a.mu.Unlock()
	if video == "" || a.running.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := a.s.Sabr.Token().State(ctx, video, false)
	g := st.Generation
	if err != nil || g == "" {
		return
	}
	if st.RenewalDue {
		a.renewDue(video)
		return
	}
	refused := a.health.get() != youtubeOK && time.Since(probedAt) >= blockedProbe
	if g == checked && !refused {
		return
	}
	a.mu.Lock()
	a.checked, a.probedAt = g, time.Now()
	a.mu.Unlock()
	ok := a.probe(ctx, video, checkAtMs, "")
	a.s.Log.Info("youtube_session checked", "generation", g, "accepted", ok)
	if ok {
		a.accepted()
		return
	}
	if g == checked {
		a.onHold("still_refused", refusedAt{})
		return
	}
	if !a.onHold("session_check", refusedAt{}) {
		a.mu.Lock()
		a.checked = ""
		a.mu.Unlock()
	}
}
