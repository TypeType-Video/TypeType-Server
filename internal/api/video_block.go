package api

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/sabr"
	"typetype.dev/server/internal/youtube"
)

// blocks remembers the verdict on a refused video for a few minutes, so reopening it does not ask YouTube again.
type blocks struct {
	mu sync.Mutex
	m  map[string]blockVerdict
}

type blockVerdict struct {
	rs *youtube.Restriction
	at time.Time
}

const blockVerdictTTL = 5 * time.Minute

func newBlocks() *blocks { return &blocks{m: map[string]blockVerdict{}} }

func (b *blocks) get(id string) (*youtube.Restriction, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	v, ok := b.m[id]
	if !ok || time.Since(v.at) > blockVerdictTTL {
		return nil, false
	}
	return v.rs, true
}

func (b *blocks) clear() {
	b.mu.Lock()
	clear(b.m)
	b.mu.Unlock()
}

func (b *blocks) put(id string, rs *youtube.Restriction) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	for k, v := range b.m {
		if now.Sub(v.at) > blockVerdictTTL {
			delete(b.m, k)
		}
	}
	b.m[id] = blockVerdict{rs, now}
}

// videoBlock tells a video YouTube refuses to everyone from a session YouTube refuses: nil when err is no refusal of
// the video itself. Age, membership, privacy, payment and lives not started belong to the video. "Video unavailable"
// is also what YouTube answers a MWEB session it no longer serves, for videos the web player still plays (#471), so
// it counts only when the web player says the same. A bot check is never the video's, and one asked of the web player,
// which has no session, says nothing: the session then has to play another video. The web player goes out through the
// same exit, so neither is believed while YouTube refuses the server.
func (s *Server) videoBlock(ctx context.Context, id string, err error) *youtube.Restriction {
	rs := refusalOf(err)
	if rs == nil {
		return nil
	}
	if rs.Code == providerBlockedErr {
		s.acceptance.suspect()
		return nil
	}
	if !fromExit(rs) {
		s.blocks.put(id, rs)
		return rs
	}
	if s.acceptance.trouble() != youtubeOK {
		return nil
	}
	if v, ok := s.blocks.get(id); ok {
		return v
	}
	web, werr := s.YT.Playability(ctx, id)
	if werr != nil {
		return nil
	}
	if web == nil {
		s.acceptance.suspect()
		s.blocks.put(id, nil)
		return nil
	}
	if web.Code == providerBlockedErr {
		web = rs
	}
	if s.exitRefuses(ctx, id, web) {
		s.acceptance.exitRefused(id, web)
		return nil
	}
	s.blocks.put(id, web)
	return web
}

func refusalOf(err error) *youtube.Restriction {
	var ref *sabr.Refusal
	if !errors.As(err, &ref) {
		return nil
	}
	return youtube.CheckPlayability(ref.PlayabilityStatus())
}

// blockedBody is the error body of a video YouTube refuses to everyone: the restriction, the video on YouTube, and
// whether this instance can connect a Google account, which plays age-restricted and members-only videos.
type blockedBody struct {
	httpx.ErrorBody
	Restriction           string `json:"restriction"`
	YoutubeURL            string `json:"youtubeUrl"`
	YoutubeLoginAvailable bool   `json:"youtubeLoginAvailable"`
}

const providerBlockedMessage = "The video provider is blocking requests from this TypeType server. Try a VPN or another outbound network for the server, then retry."

// writeBlocked answers a YouTube refusal as extractionFailureStatus and extractionBadRequestStatus do for YouTube:
// content restrictions 403, gone content 404, lives and premieres not started 409, bot checks 503. A video that
// needs a Google account answers youtube_session_required when the instance can connect one.
func (s *Server) writeBlocked(w http.ResponseWriter, r *http.Request, id string, rs *youtube.Restriction) {
	status, msg, code := http.StatusForbidden, rs.Message, rs.Code
	switch rs.Code {
	case "provider_access_blocked":
		w.Header().Set("Retry-After", "60")
		httpx.Error(w, r, http.StatusServiceUnavailable, providerBlockedMessage, rs.Code)
		return
	case "content_unavailable":
		status = http.StatusNotFound
	case "live_not_started", "scheduled_premiere":
		status = http.StatusConflict
	}
	login := s.youtubeCrypto() != nil
	if login && (rs.Code == "age_restricted" || rs.Code == "members_only") {
		status, msg, code = http.StatusBadRequest, "Connect YouTube to access this video", "youtube_session_required"
	}
	body := blockedBody{ErrorBody: httpx.ErrorBody{Error: msg, Code: code}, Restriction: rs.Code,
		YoutubeURL: "https://www.youtube.com/watch?v=" + id, YoutubeLoginAvailable: login}
	if rid := httpx.RequestID(r.Context()); rid != "" {
		body.RequestID = &rid
	}
	httpx.JSON(w, status, body)
}
