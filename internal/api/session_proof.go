package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"typetype.dev/server/internal/sabr"
)

const (
	proofWait = 10 * time.Second
	// proofTailMs is what a check leaves to play: past the end of a video YouTube has no media to send.
	proofTailMs = 10_000
)

// errNoMedia is YouTube answering the player, then sending no media to its session. The player alone proves nothing: on
// 2026-12-30 an exit was kept for a day that answered every player and asked every session for a reload it refused.
var errNoMedia = errors.New("YouTube sends no media")

// trial opens a session to judge an exit by, with the lightest H.264 video; nil when the video has no such format.
func (a *acceptance) trial(info *sabr.Info, videoID string, atMs int64) *sabr.Session {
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
		return nil
	}
	if !info.Broadcast && info.DurationMs > 0 {
		atMs = min(atMs, max(0, info.DurationMs-proofTailMs))
	}
	return a.s.Sabr.Create(info, videoID, sabr.ProbeUser, video, audio, atMs, false, 0)
}

// accepts is SabrEgressExitCheck: a session opened two minutes into the video is accepted (protection 1 and media) or
// not (on hold, refused, or nothing within proofWait). YouTube serves the start of a video even to a session on hold,
// so only a start away from zero tells. The playback info is fresh, from the candidate session when one is given: a
// cached one may come from a session already replaced. A video the player or the reload refuses may have been removed
// since it was played, so the reference video then decides.
func (a *acceptance) accepts(ctx context.Context, videoID string, atMs int64, candidate string) bool {
	info, err := a.s.Sabr.Token().Fresh(ctx, videoID, candidate)
	if err != nil {
		if refusalOf(err) != nil && videoID != referenceVideo {
			return a.accepts(ctx, referenceVideo, checkAtMs, candidate)
		}
		return false
	}
	ss := a.trial(info, videoID, atMs)
	if ss == nil {
		return false
	}
	defer a.s.Sabr.Release(ss)
	for deadline := time.Now().Add(proofWait); time.Now().Before(deadline) && ctx.Err() == nil; ss.Wait(ctx, 250*time.Millisecond) {
		if ss.Protection() >= 2 {
			return false
		}
		if kind, _ := ss.Failure(); kind != "" {
			return kind == sabr.FailSessionChanged && videoID != referenceVideo && a.accepts(ctx, referenceVideo, checkAtMs, candidate)
		}
		if ss.Protection() == 1 && ss.Served() > 0 {
			return true
		}
	}
	return false
}

// serves tells whether an exit plays anything at all: YouTube sends the start of a video even to a session on hold, so
// an exit that sends nothing there refuses the server whatever the session. Only a refusal or errNoMedia says so.
func (a *acceptance) serves(ctx context.Context, videoID, candidate string) error {
	info, err := a.s.Sabr.Token().Fresh(ctx, videoID, candidate)
	if err != nil {
		return err
	}
	ss := a.trial(info, videoID, 0)
	if ss == nil {
		return nil
	}
	defer a.s.Sabr.Release(ss)
	for deadline := time.Now().Add(proofWait); time.Now().Before(deadline) && ctx.Err() == nil; ss.Wait(ctx, 250*time.Millisecond) {
		if ss.Served() > 0 || ss.Protection() >= 2 {
			return nil
		}
		switch kind, msg := ss.Failure(); kind {
		case "":
		case sabr.FailSessionChanged, sabr.FailUpstreamRefused:
			return errNoMedia
		default:
			return errors.New(msg)
		}
	}
	return context.DeadlineExceeded
}
