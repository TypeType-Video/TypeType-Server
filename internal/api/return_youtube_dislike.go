package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"typetype.dev/server/internal/cache"
)

const (
	rydAPI          = "https://returnyoutubedislikeapi.com"
	rydWait         = 1500 * time.Millisecond
	rydTimeout      = 10 * time.Second
	rydTTL          = 24 * time.Hour
	rydCooldown     = time.Minute
	rydOverused     = 15 * time.Minute
	unknownDislikes = int64(-1)
)

var errRydOverused = errors.New("return youtube dislike: too many requests")

// returnYoutubeDislike asks Return YouTube Dislike for the estimate YouTube no longer gives. The API allows 100
// requests a minute and 10,000 a day, so answers are kept a day and a refusal pauses it.
type returnYoutubeDislike struct {
	cache  *cache.Cache
	client *http.Client
	mu     sync.Mutex
	until  map[string]time.Time
	log    *slog.Logger
}

func newReturnYoutubeDislike(c *cache.Cache, log *slog.Logger) *returnYoutubeDislike {
	return &returnYoutubeDislike{cache: c, client: &http.Client{Timeout: rydTimeout}, until: map[string]time.Time{}, log: log}
}

// youtubeDislikes starts the lookup beside the page's own requests; the returned function waits for it, at most
// rydWait from now. It asks nothing unless the administrator turned it on.
func (s *Server) youtubeDislikes(ctx context.Context, id string) func() int64 {
	st, err := s.Admin.Get(ctx)
	if err != nil || !st.ReturnYoutubeDislikeEnabled {
		return func() int64 { return unknownDislikes }
	}
	api := rydAPI
	if st.ReturnYoutubeDislikeURL != nil {
		api = *st.ReturnYoutubeDislikeURL
	}
	done := make(chan int64, 1)
	go func() { done <- s.ryd.count(api, id) }()
	limit := time.After(rydWait)
	return func() int64 {
		select {
		case n := <-done:
			return n
		default:
		}
		select {
		case n := <-done:
			return n
		case <-limit:
		case <-ctx.Done():
		}
		return unknownDislikes
	}
}

func (d *returnYoutubeDislike) count(api, id string) int64 {
	ctx, cancel := context.WithTimeout(context.Background(), rydTimeout)
	defer cancel()
	key := "go:ryd:v1:" + api + ":" + id
	if v, ok, _ := d.cache.Get(ctx, key); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	if d.paused(api) {
		return unknownDislikes
	}
	n, err := d.fetch(ctx, api, id)
	if err != nil {
		d.log.Warn("return youtube dislike unavailable", "videoId", id, "err", err)
		d.pause(api, err)
		return unknownDislikes
	}
	d.cache.Set(ctx, key, strconv.FormatInt(n, 10), rydTTL)
	return n
}

func (d *returnYoutubeDislike) paused(api string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Now().Before(d.until[api])
}

func (d *returnYoutubeDislike) pause(api string, err error) {
	wait := rydCooldown
	if errors.Is(err, errRydOverused) {
		wait = rydOverused
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.until[api] = time.Now().Add(wait)
}

// fetch answers unknownDislikes for a video the service does not know.
func (d *returnYoutubeDislike) fetch(ctx context.Context, api, id string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, api+"/votes?videoId="+url.QueryEscape(id), nil)
	if err != nil {
		return unknownDislikes, err
	}
	res, err := d.client.Do(req)
	if err != nil {
		return unknownDislikes, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusBadRequest:
		return unknownDislikes, nil
	case http.StatusTooManyRequests:
		return unknownDislikes, errRydOverused
	default:
		return unknownDislikes, errors.New("return youtube dislike HTTP " + res.Status)
	}
	var votes struct {
		Dislikes *int64 `json:"dislikes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&votes); err != nil {
		return unknownDislikes, err
	}
	if votes.Dislikes == nil || *votes.Dislikes < 0 {
		return unknownDislikes, nil
	}
	return *votes.Dislikes, nil
}
