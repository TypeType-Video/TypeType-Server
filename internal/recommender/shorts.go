package recommender

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"
)

// ShortsRequest is what the service needs to choose the next Shorts: contract_shorts.py describes each field.
type ShortsRequest struct {
	Now        int64           `json:"now"`
	Seed       int64           `json:"seed"`
	Limit      int             `json:"limit"`
	Watches    []ShortWatch    `json:"watches"`
	Finished   []FinishedVideo `json:"finished"`
	Recent     []Short         `json:"recent"`
	Candidates []Short         `json:"candidates"`
	Interests  []string        `json:"interests"`
	Hidden     []string        `json:"hidden"`
	Channels   []string        `json:"channels,omitempty"`
	// Memory is what an earlier answer said to keep.
	Memory string `json:"memory,omitempty"`
}

type ShortWatch struct {
	Title      string  `json:"title"`
	ChannelURL string  `json:"channel_url"`
	Subject    string  `json:"subject,omitempty"`
	Duration   float64 `json:"duration_s"`
	Watched    float64 `json:"watched_s"`
	Refused    bool    `json:"refused,omitempty"`
	At         int64   `json:"at"`
	Key        uint32  `json:"key,omitempty"`
}

type FinishedVideo struct {
	Title      string `json:"title"`
	ChannelURL string `json:"channel_url"`
}

type Short struct {
	URL        string  `json:"url"`
	Key        uint32  `json:"key,omitempty"`
	Title      string  `json:"title"`
	ChannelURL string  `json:"channel_url"`
	Subject    string  `json:"subject,omitempty"`
	Gain       float64 `json:"gain"`
	Views      int64   `json:"views"`
	Uploaded   int64   `json:"uploaded"`
	Followed   bool    `json:"followed,omitempty"`
}

// ShortsAnswer names Shorts among the candidates, and what to have at hand for the next request.
type ShortsAnswer struct {
	Videos []struct {
		URL string `json:"url"`
	} `json:"videos"`
	Subjects []string `json:"subjects"`
	Channels []string `json:"channels"`
	// Memory is empty while there is nothing new to keep.
	Memory string `json:"memory"`
	// Pictures names the candidates it would like to see.
	Pictures []string `json:"pictures"`
}

// ShortPictures are a few moments of a Short, as JPEG, under the key the requests give it.
type ShortPictures struct {
	Key    uint32   `json:"key"`
	Frames [][]byte `json:"frames"`
}

// Whole is false when a moment is missing.
func (s ShortPictures) Whole() bool {
	return !slices.ContainsFunc(s.Frames, func(f []byte) bool { return len(f) == 0 })
}

const (
	shortsFailures = 3
	shortsRest     = time.Minute
	// shortsUnknown is how long a service from before the Shorts is left alone.
	shortsUnknown = 10 * time.Minute
)

// Shorts asks the service for the next Shorts while someone scrolls: it waits very little, and stops asking a service
// that does not answer.
type Shorts struct {
	client  *Client
	metrics *Metrics
	log     *slog.Logger

	mu       sync.Mutex
	failures int
	failedAt time.Time
	restsTo  time.Time
	trying   bool
}

func NewShorts(client *Client, m *Metrics, log *slog.Logger) *Shorts {
	return &Shorts{client: client, metrics: m, log: log}
}

// Resting tells whether the service is left alone; when its rest is over, one request alone finds out how it is.
func (s *Shorts) Resting(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures < shortsFailures {
		return false
	}
	if now.Before(s.restsTo) || s.trying {
		return true
	}
	s.trying = true
	return false
}

// Next is false when the service did not choose: too slow, down, or too old.
func (s *Shorts) Next(ctx context.Context, req ShortsRequest) (ShortsAnswer, bool) {
	started := time.Now()
	var out ShortsAnswer
	body, err := json.Marshal(req)
	if err != nil {
		s.told(started, 0, "encode")
		return out, false
	}
	status, text, failure := s.client.send(ctx, http.MethodPost, "/v1/shorts/next", body, s.client.cfg.ShortsTimeout)
	if failure == "" && status == http.StatusOK && json.Unmarshal(text, &out) != nil {
		status, failure = 0, "invalid JSON"
	}
	if ctx.Err() != nil {
		// The person left: that says nothing of the service.
		s.mu.Lock()
		s.trying = false
		s.mu.Unlock()
		return ShortsAnswer{}, false
	}
	s.told(started, status, failure)
	if status != http.StatusOK || failure != "" {
		s.metrics.ShortsFallbacks.Add(1)
		return ShortsAnswer{}, false
	}
	s.metrics.ShortsPages.Add(1)
	s.metrics.ShortsMillis.Add(time.Since(started).Milliseconds())
	return out, true
}

// Pictures hands over what the recommender asked to see. It reads them in its own time, and does without the ones that
// get lost.
func (s *Shorts) Pictures(ctx context.Context, shorts []ShortPictures) {
	body, err := json.Marshal(map[string][]ShortPictures{"shorts": shorts})
	if err != nil {
		return
	}
	status, _, failure := s.client.send(ctx, http.MethodPost, "/v1/shorts/pictures", body, s.client.cfg.RequestTimeout)
	if failure != "" || status != http.StatusNoContent {
		s.log.Debug("pictures of Shorts not taken", "status", status, "failure", failure)
	}
}

func (s *Shorts) told(started time.Time, status int, failure string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trying = false
	switch status {
	case http.StatusOK:
		s.failures = 0
	case http.StatusNotFound:
		s.failures, s.restsTo = shortsFailures, time.Now().Add(shortsUnknown)
	default:
		if started.Before(s.failedAt) {
			// One hiccup fails everyone who was waiting: it counts once.
			return
		}
		s.failures++
		s.failedAt = time.Now()
		s.restsTo = s.failedAt.Add(shortsRest)
	}
	if s.failures >= shortsFailures {
		s.log.Warn("shorts recommender left alone", "status", status, "failure", failure, "until", s.restsTo)
	}
}
