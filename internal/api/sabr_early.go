package api

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"typetype.dev/server/internal/sabr"
)

// earlySession starts the playback session the web player is about to ask for, as soon as the page asks for the
// bootstrap: the player only creates it after loading its code, a few hundred milliseconds later, and finds it
// prewarmed under the same key. The formats are the ones the web player picks by default (defaultSabrItag and
// pickSabrAudio): the highest height not above the one the page sends, else the viewer's default quality, H.264 first,
// then VP9, then AV1, and the default audio, without the codecs the page says the browser lacks, never HDR (the web takes
// it only on an HDR display). A guess the player does not confirm costs the initialization segments and a few seconds
// of media, and the idle sweep releases it.
func (s *Server) earlySession(r *http.Request, id string, in *sabr.Info) {
	if in == nil || in.Live || strings.EqualFold(os.Getenv("SABR_EARLY_SESSION"), "off") {
		return
	}
	user := s.optionalUserID(r)
	limit := 1080
	if h, ok := askedQuality(r); ok {
		limit = h
	} else if user != "" && !strings.HasPrefix(user, "guest:") {
		ctx, cancel := context.WithTimeout(r.Context(), 300*time.Millisecond)
		var q string
		if s.DB.QueryRow(ctx, "SELECT default_quality FROM settings WHERE user_id = $1", user).Scan(&q) == nil {
			if h, err := strconv.Atoi(strings.TrimSuffix(strings.SplitN(q, "p", 2)[0], " ")); err == nil && h > 0 {
				limit = h
			}
		}
		cancel()
	}
	without := strings.Split(r.URL.Query().Get("without"), ",")
	video := defaultWebVideo(in, limit, slices.Contains(without, "avc"))
	audio := defaultWebAudio(id, in, slices.Contains(without, "aac"))
	if video == nil || audio == nil {
		return
	}
	start := linkOrSavedStart(r.URL.Query(), in.DurationMs)
	if start == 0 && user != "" && !strings.HasPrefix(user, "guest:") && r.URL.Query().Get("t") == "" {
		start = s.savedResumeMs(r.Context(), user, id, in.DurationMs)
	}
	if start > 0 && s.refusals.holds(id, time.Now()) {
		s.sabrTrace(r, "sabr_early", nil, "videoId", id, "outcome", "resume_refused")
		return
	}
	vi, ai := video.Itag, audio.Itag
	p := playbackRequest{VideoItag: &vi, AudioItag: &ai, StartTimeMs: &start, AudioTrackID: audio.AudioTrackID()}
	owner := user
	if owner == "" {
		owner = id
	}
	key := prewarmKey(user, id, p, start)
	if s.Sabr.HasPrewarmed(key) {
		s.sabrTrace(r, "sabr_early", nil, "videoId", id, "outcome", "already_prepared")
		return
	}
	ss := s.Sabr.Create(in, id, owner, video, audio, start, false, 0)
	s.Sabr.Remember(key, ss, start)
	s.sabrTrace(r, "sabr_early", ss, "outcome", "started", "user", userKind(user), "qualityLimit", limit, "videoItag", vi,
		"audioItag", ai, "startMs", start)
}

// linkOrSavedStart is where the page says the player will start: the time in the link, or the position a visitor
// without an account keeps in the browser (savedMs), judged like a position the server saved.
func linkOrSavedStart(q url.Values, durationMs int64) int64 {
	if t := q.Get("t"); t != "" {
		if n, err := strconv.ParseInt(strings.TrimSuffix(t, "s"), 10, 64); err == nil && n > 0 {
			return n * 1000
		}
		return 0
	}
	if saved, err := strconv.ParseInt(q.Get("savedMs"), 10, 64); err == nil && saved > 0 {
		return resumeFrom(saved, durationMs)
	}
	return 0
}

// askedQuality is the height the web player will start at, which it sends with the bootstrap: for "auto" it depends on
// the screen and the measured speed, which only the browser knows.
func askedQuality(r *http.Request) (int, bool) {
	h, err := strconv.Atoi(strings.TrimSuffix(r.URL.Query().Get("quality"), "p"))
	return h, err == nil && h > 0
}

// defaultWebAudio is pickSabrAudio: the first stream of the preferred default track, in the order the stream lists
// them, that every browser decodes. The highest bitrate AAC was a guess the player never confirmed (5.1 at 384 kbps
// against its stereo 128 kbps), so every early session went unused.
func defaultWebAudio(id string, in *sabr.Info, noAAC bool) *sabr.Format {
	_, streams := sabrStreams(id, in)
	r := streamResponse{AudioStreams: streams}
	applyAudioContract(&r)
	for _, a := range streams {
		if r.PreferredDefaultAudioTrackID != nil && (a.AudioTrackID == nil || *a.AudioTrackID != *r.PreferredDefaultAudioTrackID) {
			continue
		}
		if a.Codec == nil || *a.Codec != "opus" && (noAAC || !strings.HasPrefix(*a.Codec, "mp4a.")) {
			continue
		}
		track := ""
		if a.AudioTrackID != nil {
			track = *a.AudioTrackID
		}
		return in.SelectAudio(a.Itag, track)
	}
	return in.SelectAudio(0, "")
}

func webCodecRank(mime string) int {
	switch {
	case strings.Contains(mime, "avc1"):
		return 0
	case strings.Contains(mime, "vp9") || strings.Contains(mime, "vp09"):
		return 1
	case strings.Contains(mime, "av01"):
		return 2
	}
	return 3
}

func defaultWebVideo(in *sabr.Info, limit int, noAVC bool) *sabr.Format {
	tier := func(f *sabr.Format) int {
		if n, err := strconv.Atoi(strings.SplitN(f.QualityLabel, "p", 2)[0]); err == nil && n > 0 {
			return n
		}
		return f.Height
	}
	var best *sabr.Format
	for i := range in.Formats {
		f := &in.Formats[i]
		if !f.IsVideo() || f.IsHDR() || in.SelectVideo(f.Itag) == nil || webCodecRank(f.MimeType) > 2 || noAVC && webCodecRank(f.MimeType) == 0 || tier(f) > limit {
			continue
		}
		switch {
		case best == nil, tier(f) > tier(best):
			best = f
		case tier(f) == tier(best) && webCodecRank(f.MimeType) < webCodecRank(best.MimeType):
			best = f
		case tier(f) == tier(best) && webCodecRank(f.MimeType) == webCodecRank(best.MimeType) && f.Bitrate > best.Bitrate:
			best = f
		}
	}
	return best
}

// savedResumeMs is where the web player resumes a video (resolveWatchStartTime): the saved position when it is at
// least 5 s in and not near the end, else the start. The early session must start there too, or the player's own
// create finds nothing prepared for it.
func (s *Server) savedResumeMs(ctx context.Context, user, id string, durationMs int64) int64 {
	ctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	var saved int64
	if s.DB.QueryRow(ctx, "SELECT position FROM progress WHERE user_id = $1 AND video_url = $2", user,
		"https://www.youtube.com/watch?v="+id).Scan(&saved) != nil {
		return 0
	}
	return resumeFrom(saved, durationMs)
}

func resumeFrom(savedMs, durationMs int64) int64 {
	if savedMs < 5000 {
		return 0
	}
	if durationMs > 0 {
		left := durationMs - savedMs
		if left <= 15000 || savedMs*100 >= durationMs*95 && left <= 180000 {
			return 0
		}
	}
	return savedMs
}
