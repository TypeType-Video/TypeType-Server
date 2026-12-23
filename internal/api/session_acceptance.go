package api

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"typetype.dev/server/internal/sabr"
	"typetype.dev/server/internal/youtube"
)

// acceptance is TokenSessionAcceptance with TokenSessionWatch: YouTube rates a token session when it is minted and
// the verdict sticks to it. Since 2026-12-03 it puts most new sessions on hold (#471), so a session is replaced only
// by a candidate YouTube already accepted: on hold, and when the identity nears its hourly player limit. Only when no
// candidate passes is the egress moved. Every new session is checked with the last video played.
type acceptance struct {
	s        *Server
	rotation *egressRotation
	tries    int
	gap      time.Duration
	// probe, candidate and promote are accepts, Token().Candidate and Token().Promote; tests replace them.
	probe     func(ctx context.Context, videoID string, atMs int64, candidate string) bool
	candidate func(ctx context.Context) (string, error)
	promote   func(ctx context.Context, generation string) error
	player    func(ctx context.Context, videoID, candidate string) error
	health    *youtubeHealth
	memory    *exitMemory
	running   atomic.Bool
	repairing atomic.Bool
	proven    atomic.Bool
	restUntil atomic.Int64
	dueUntil  atomic.Int64
	mu        sync.Mutex
	lastVideo string
	doubts    map[string]*youtube.Restriction
	checked   string
	probedAt  time.Time
}

// refusedAt is the video and position YouTube refused, checked with the last video played.
type refusedAt struct {
	videoID string
	atMs    int64
}

const (
	acceptanceRest = 2 * time.Minute
	// repairedRest lets the sessions opened before a repair fail without starting another one.
	repairedRest = 20 * time.Second
	// dueRest spaces the renewals that found no candidate: the session in use still plays, and every candidate is a
	// new identity YouTube counts against the exit.
	dueRest = 10 * time.Minute
	// checkAtMs is two minutes in: YouTube serves the start of a video even to a session on hold. A refusal before
	// minRefusedAtMs is checked there too.
	checkAtMs      = 120_000
	minRefusedAtMs = 10_000
)

func (s *Server) startAcceptance() {
	a := &acceptance{s: s, rotation: newEgressRotation(s), tries: 30, gap: 2 * time.Second, memory: &exitMemory{db: s.DB}}
	a.health = newYoutubeHealth(func(state youtubeState) {
		if state != youtubeOK {
			s.blocks.clear()
		}
		s.notices.youtubeChanged(state)
		s.Log.Warn("youtube_health", "state", state)
	})
	a.probe = a.accepts
	a.candidate = func(ctx context.Context) (string, error) { return s.Sabr.Token().Candidate(ctx) }
	a.promote = func(ctx context.Context, g string) error { return s.Sabr.Token().Promote(ctx, g) }
	a.player = func(ctx context.Context, videoID, candidate string) error {
		_, err := s.Sabr.Token().Fresh(ctx, videoID, candidate)
		return err
	}
	if a.rotation != nil {
		s.YT.OnCut(a.rotation.settled)
	}
	if v := os.Getenv("YOUTUBE_SESSION_REPLACEMENTS"); v != "" {
		if n, ok := atoiBounded(v, 0, 60); ok {
			a.tries = n
		}
	}
	s.acceptance = a
	s.YT.OnAnswered((&exitPace{suspect: a.tooSlow}).answered)
	s.Sabr.SetOnHold(func(reason, videoID string, atMs int64) {
		if reason == "sabr_"+sabr.FailUpstreamRefused {
			s.refusals.refused(videoID, time.Now())
		}
		a.onHold(reason, refusedAt{videoID, atMs})
	})
	go a.watch()
}

func atoiBounded(v string, lo, hi int) (int, bool) {
	n := 0
	for _, c := range strings.TrimSpace(v) {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return min(max(n, lo), hi), true
}

func (a *acceptance) played(videoID string) {
	a.mu.Lock()
	a.lastVideo = videoID
	a.mu.Unlock()
}

// onHold starts one recovery; signals during one are dropped, and so are those within a rest after a session
// was replaced or the exit moved, longer when nothing passed. After a session was kept they are not: a refusal right
// after means the check was wrong, as when the exit goes on hold one video after another.
func (a *acceptance) onHold(reason string, refused refusedAt) bool {
	if time.Now().UnixMilli() < a.restUntil.Load() || !a.running.CompareAndSwap(false, true) {
		return false
	}
	a.repairing.Store(true)
	a.mu.Lock()
	last := a.lastVideo
	a.mu.Unlock()
	if last == "" {
		last = refused.videoID
	}
	if last == "" {
		last = referenceVideo
	}
	go func() {
		defer a.running.Store(false)
		defer a.repairing.Store(false)
		kept := a.recover(reason, last, refused)
		a.settle(kept)
		if kept {
			return
		}
		rest := acceptanceRest
		if a.health != nil && a.health.get() == youtubeOK {
			rest = repairedRest
		}
		a.restUntil.Store(time.Now().Add(rest).UnixMilli())
	}()
	return true
}

// passes checks the last video played, which tells the exit from a video unplayable for its own reasons, and the
// refused video where it was refused, which tells a session already on hold for some videos and not yet for others.
func (a *acceptance) passes(ctx context.Context, last string, refused refusedAt, candidate string) bool {
	if !a.probe(ctx, last, checkAtMs, candidate) {
		return false
	}
	if refused.videoID == "" || refused.videoID == last && refused.atMs < minRefusedAtMs {
		return true
	}
	at := refused.atMs
	if at < minRefusedAtMs {
		at = checkAtMs
	}
	return a.probe(ctx, refused.videoID, at, candidate)
}

// recover reports whether the session was kept. An exit never accepted since the server started gets fewer candidates
// than one that worked: another exit is the likelier repair.
func (a *acceptance) recover(reason, last string, refused refusedAt) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if a.passes(ctx, last, refused, "") {
		a.s.Log.Info("youtube_session kept", "reason", reason, "refusedVideo", refused.videoID, "atMs", refused.atMs)
		a.accepted()
		return true
	}
	a.health.set(youtubeRecovering)
	moves := a.rotation != nil && a.rotation.ready()
	tries := a.tries
	if moves && !a.proven.Load() {
		tries = min(tries, exitCandidates)
	}
	if a.hunt(ctx, reason, last, refused, tries, moves) == exitAccepted {
		a.accepted()
		return false
	}
	a.leave(ctx, reason, last)
	return false
}

// leave asks for another exit, then tells whether YouTube serves this server.
func (a *acceptance) leave(ctx context.Context, reason, last string) {
	if a.rotation != nil {
		ok := a.rotation.rotate(ctx, reason, last)
		a.s.Log.Warn("youtube_session exit asked", "reason", reason, "accepted", ok)
		if ok {
			a.accepted()
			return
		}
	}
	if a.probe(ctx, last, checkAtMs, "") {
		a.accepted()
		return
	}
	a.health.set(youtubeBlocked)
}

func (a *acceptance) accepted() {
	a.proven.Store(true)
	a.health.set(youtubeOK)
	a.s.refusals.accepted()
}

// accepts is SabrEgressExitCheck: a session opened two minutes into the video, with the lightest H.264 video, is
// accepted (protection 1 with a request answered) or not (on hold, refused, or nothing within 10 s). YouTube
// serves the start of a video even to a session on hold, so only a start away from zero tells. The playback info is
// fresh, from the candidate session when one is given: a cached one may come from a session already replaced. A video
// the player refuses may have been removed since it was played, so the reference video then decides.
func (a *acceptance) accepts(ctx context.Context, videoID string, atMs int64, candidate string) bool {
	info, err := a.s.Sabr.Token().Fresh(ctx, videoID, candidate)
	if err != nil {
		if refusalOf(err) != nil && videoID != referenceVideo {
			return a.accepts(ctx, referenceVideo, checkAtMs, candidate)
		}
		return false
	}
	audio := info.SelectAudio(0, "")
	var video *sabr.Format
	for i := range info.Formats {
		f := &info.Formats[i]
		if f.IsVideo() && strings.Contains(f.MimeType, "avc1") && (video == nil || f.Height < video.Height ||
			f.Height == video.Height && f.Bitrate < video.Bitrate) {
			video = f
		}
	}
	if audio == nil || video == nil {
		return false
	}
	ss := a.s.Sabr.Create(info, videoID, sabr.ProbeUser, video, audio, atMs, false, 0)
	defer a.s.Sabr.Release(ss)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if kind, _ := ss.Failure(); kind != "" {
			return false
		}
		switch p := ss.Protection(); {
		case p >= 2:
			return false
		case p == 1 && ss.Requests() > 0:
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}
