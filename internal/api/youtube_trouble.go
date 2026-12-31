package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/youtube"
)

const (
	recoveringRetry    = 2 * time.Second
	blockedRetry       = time.Minute
	recoveringMessage  = "YouTube is blocking this server. It is switching to another connection."
	providerBlockedErr = "provider_access_blocked"
)

// trouble is the state to answer a failed playback with: a session being checked counts as a repair, since the
// answer is not known yet.
func (a *acceptance) trouble() youtubeState {
	if a == nil || a.health == nil {
		return youtubeOK
	}
	if a.repairing.Load() {
		return youtubeRecovering
	}
	return a.health.get()
}

// suspect starts a check of the session after a refusal that is not the video's.
func (a *acceptance) suspect() {
	if a != nil && a.trouble() == youtubeOK && !a.health.trusted() {
		a.onHold("player_refused", refusedAt{})
	}
}

// exitRefused starts a repair once YouTube refused a video known to play through this exit. The rest after a repair
// does not apply, since that repair had passed; a renewal already looking for a session counts as the repair.
func (a *acceptance) exitRefused(videoID string, rs *youtube.Restriction) {
	if a.trouble() != youtubeOK {
		return
	}
	a.doubt(videoID, rs)
	a.restUntil.Store(0)
	if !a.onHold("exit_refused", refusedAt{}) {
		a.health.set(youtubeRecovering)
	}
}

// doubt keeps the refusal of a video until the check it starts tells whose it is.
func (a *acceptance) doubt(videoID string, rs *youtube.Restriction) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.doubts == nil {
		a.doubts = map[string]*youtube.Restriction{}
	}
	a.doubts[videoID] = rs
}

// settle gives the doubted refusals back to their videos when the session was kept. Without it the player, told to
// retry, starts a whole check every few seconds for a video that will never play.
func (a *acceptance) settle(kept bool) {
	a.mu.Lock()
	doubts := a.doubts
	a.doubts = nil
	a.mu.Unlock()
	if !kept {
		return
	}
	for id, rs := range doubts {
		a.s.blocks.put(id, rs)
	}
}

// exitRefuses reports whether rs comes from the exit and not from the video.
func (s *Server) exitRefuses(ctx context.Context, id string, rs *youtube.Restriction) bool {
	if rs == nil || !fromExit(rs) {
		return false
	}
	if v, _ := s.blocks.get(id); v != nil {
		return false
	}
	return !s.exitServes(ctx, id, "")
}

// exitServes asks for another video through the same exit, with the candidate session or, without one, the session in
// use. YouTube tells an exit it refuses that ordinary videos are gone or blocked in its country, so a refusal speaks
// for the video only when others play. Asked without a session, YouTube wants a proof that it is no bot through nearly
// every VPN exit, those that serve thousands of viewers included, so that answer tells nothing of the exit.
func (s *Server) exitServes(ctx context.Context, refusedID, candidate string) bool {
	a := s.acceptance
	if a == nil || a.health == nil || a.player == nil {
		return true
	}
	a.mu.Lock()
	last := a.lastVideo
	a.mu.Unlock()
	refused := false
	for _, id := range []string{last, referenceVideo} {
		if id == "" || id == refusedID {
			continue
		}
		err := a.player(ctx, id, candidate)
		if err == nil {
			return true
		}
		refused = refused || refusalOf(err) != nil || errors.Is(err, errNoMedia)
	}
	return !refused
}

// waits reports whether videoID was already refused during the repair under way: asking YouTube again before it ends
// would only be refused again.
func (a *acceptance) waits(videoID string) bool {
	return a != nil && a.health != nil && a.trouble() == youtubeRecovering && a.health.wasRefused(videoID)
}

type troubleBody struct {
	httpx.ErrorBody
	Recovering   bool  `json:"recovering"`
	Retryable    bool  `json:"retryable"`
	RetryAfterMs int64 `json:"retryAfterMs"`
}

// writeTrouble answers a playback that failed because YouTube refuses the server, and reports whether it did.
func (s *Server) writeTrouble(w http.ResponseWriter, r *http.Request, videoID string) bool {
	state := s.acceptance.trouble()
	if state == youtubeOK {
		return false
	}
	msg, retry := providerBlockedMessage, blockedRetry
	if state == youtubeRecovering {
		msg, retry = recoveringMessage, recoveringRetry
		s.acceptance.health.refuse(videoID)
	}
	body := troubleBody{ErrorBody: httpx.ErrorBody{Error: msg, Code: providerBlockedErr},
		Recovering: state == youtubeRecovering, Retryable: true, RetryAfterMs: retry.Milliseconds()}
	if id := httpx.RequestID(r.Context()); id != "" {
		body.RequestID = &id
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())))
	httpx.JSON(w, http.StatusServiceUnavailable, body)
	return true
}

// writeRefusal answers a token session YouTube refused: the video's own restriction, or the server's trouble.
func (s *Server) writeRefusal(w http.ResponseWriter, r *http.Request, videoID string, err error) bool {
	if rs := s.videoBlock(r.Context(), videoID, err); rs != nil {
		s.writeBlocked(w, r, videoID, rs)
		return true
	}
	if s.writeTrouble(w, r, videoID) {
		return true
	}
	if rs := refusalOf(err); rs != nil && rs.Code == providerBlockedErr {
		s.writeBlocked(w, r, videoID, rs)
		return true
	}
	return false
}

// fromExit tells the restrictions an exit YouTube refuses gets for ordinary videos.
func fromExit(rs *youtube.Restriction) bool {
	return rs.Code == "content_unavailable" || rs.Code == "geographic_restriction" || rs.Code == providerBlockedErr
}
