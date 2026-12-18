package api

import (
	"net/http"
	"strconv"
	"time"

	"typetype.dev/server/internal/httpx"
)

// feedPreparation is the first feed of a user being read: how many channels it needs, and since when.
type feedPreparation struct {
	channels int
	since    time.Time
}

// feedProgress tells a client how far the first feed is, so it can say more than "loading". Held means YouTube refuses
// the server for now: nothing moves and no time is promised.
type feedProgress struct {
	Channels    int   `json:"channels"`
	Left        int   `json:"left"`
	ElapsedMs   int64 `json:"elapsedMs"`
	RemainingMs int64 `json:"remainingMs"`
	Held        bool  `json:"held"`
}

type feedPreparingBody struct {
	Code         string        `json:"code"`
	RetryAfterMs int64         `json:"retryAfterMs"`
	Progress     *feedProgress `json:"progress,omitempty"`
}

// left is how many tabs the user still waits for, when they should all be read, and whether the line is held.
func (q *feedQueue) left(user string, now time.Time) (int, time.Duration, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := q.batches[user]
	if b == nil {
		return 0, 0, now.Before(q.held)
	}
	waiting := 0
	for _, other := range q.batches {
		waiting += min(len(other.left), len(b.left))
	}
	return len(b.left), time.Duration(float64(waiting) / q.rate * float64(time.Second)), now.Before(q.held)
}

func (f *feeds) preparation(user string, channels int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.preparing[user]; ok {
		p.channels = channels
		f.preparing[user] = p
		return
	}
	f.preparing[user] = feedPreparation{channels, time.Now()}
}

func (f *feeds) progress(user string, now time.Time) *feedProgress {
	f.mu.Lock()
	p, ok := f.preparing[user]
	f.mu.Unlock()
	if !ok {
		return nil
	}
	tabs, needs, held := f.queue.left(user, now)
	out := &feedProgress{Channels: p.channels, Left: min((tabs+1)/2, p.channels), ElapsedMs: now.Sub(p.since).Milliseconds(), Held: held}
	if !held {
		out.RemainingMs = max(0, min(needs, feedFirstWait-now.Sub(p.since))).Milliseconds()
	}
	return out
}

func (f *feeds) writePreparing(w http.ResponseWriter, user string, retry time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())))
	httpx.JSON(w, http.StatusAccepted, feedPreparingBody{"subscription_feed_preparing", retry.Milliseconds(), f.progress(user, time.Now())})
}
