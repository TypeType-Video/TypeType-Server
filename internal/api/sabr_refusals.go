package api

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"typetype.dev/server/internal/httpx"
)

// refusals remembers the videos YouTube just refused away from their start. YouTube serves the start of a video
// even to a session on hold, so a resume of a refused video fails again until the token session is accepted: a
// resume waits for one shared attempt per video, spaced by a growing backoff, instead of each reopen minting a new
// session that YouTube refuses again.
type refusals struct {
	mu sync.Mutex
	m  map[string]*refusal
}

type refusal struct {
	at, until time.Time
	backoff   time.Duration
}

const (
	refusalFirstBackoff = 4 * time.Second
	refusalMaxBackoff   = time.Minute
	refusalForget       = 10 * time.Minute
	refusalSameBurst    = 2 * time.Second
)

func newRefusals() *refusals { return &refusals{m: map[string]*refusal{}} }

// refused records a refusal and says how long the next resume waits; the store's hold signal and the create that
// saw the failure both report the same refusal, so reports within a burst count once.
func (rf *refusals) refused(videoID string, now time.Time) time.Duration {
	if rf == nil {
		return 0
	}
	rf.mu.Lock()
	defer rf.mu.Unlock()
	for id, r := range rf.m {
		if now.Sub(r.until) > refusalForget {
			delete(rf.m, id)
		}
	}
	r := rf.m[videoID]
	switch {
	case r == nil:
		r = &refusal{backoff: refusalFirstBackoff}
		rf.m[videoID] = r
	case now.Sub(r.at) < refusalSameBurst:
		return r.until.Sub(now)
	default:
		r.backoff = min(r.backoff*2, refusalMaxBackoff)
	}
	r.at, r.until = now, now.Add(r.backoff)
	return r.backoff
}

// wait says how long a resume of videoID must wait before the next attempt; zero when it may try now. Taking an
// attempt moves the gate, so resumes that arrive together share it.
func (rf *refusals) wait(videoID string, now time.Time) time.Duration {
	if rf == nil {
		return 0
	}
	rf.mu.Lock()
	defer rf.mu.Unlock()
	r := rf.m[videoID]
	if r == nil {
		return 0
	}
	if left := r.until.Sub(now); left > 0 {
		return left
	}
	r.until = now.Add(r.backoff)
	return 0
}

// holds says whether a resume of videoID waits right now, without taking the attempt: for sessions started ahead
// of the viewer, which must not spend it.
func (rf *refusals) holds(videoID string, now time.Time) bool {
	if rf == nil {
		return false
	}
	rf.mu.Lock()
	defer rf.mu.Unlock()
	r := rf.m[videoID]
	return r != nil && now.Before(r.until)
}

// played forgets a video once a session for it reached its start position.
func (rf *refusals) played(videoID string) {
	if rf == nil {
		return
	}
	rf.mu.Lock()
	delete(rf.m, videoID)
	rf.mu.Unlock()
}

// accepted forgets every refusal once the token session is accepted again, so waiting resumes go at their next try.
func (rf *refusals) accepted() {
	if rf == nil {
		return
	}
	rf.mu.Lock()
	clear(rf.m)
	rf.mu.Unlock()
}

// refuseResume tells the server's own trouble first: starting the video over would be refused as well.
func (s *Server) refuseResume(w http.ResponseWriter, r *http.Request, videoID string, retry time.Duration) {
	if !s.writeTrouble(w, r, videoID) {
		resumeRefused(w, r, retry)
	}
}

// resumeRefused answers a resume YouTube refuses: retryable after Retry-After, and the start of the video still
// plays, so clients can offer to start over.
func resumeRefused(w http.ResponseWriter, r *http.Request, retry time.Duration) {
	secs := max(1, int((retry+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	body := map[string]any{"error": "YouTube refuses to resume this video for now", "code": "resume_refused",
		"retryable": true, "retryAfterMs": secs * 1000, "startOver": true}
	if id := httpx.RequestID(r.Context()); id != "" {
		body["requestId"] = id
	}
	httpx.JSON(w, http.StatusServiceUnavailable, body)
}
