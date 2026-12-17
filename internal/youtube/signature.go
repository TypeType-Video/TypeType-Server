package youtube

import (
	"context"
	"sync"
	"time"
)

// signature keeps the current player's signature timestamp. The anonymous WEB player answers UNPLAYABLE without it,
// and that answer has no end screen.
type signature struct {
	mu       sync.Mutex
	fetch    func(context.Context) (int64, error)
	value    int64
	at       time.Time
	failedAt time.Time
}

// UseSignatureTimestamp names where the current player's signature timestamp comes from.
func (c *Client) UseSignatureTimestamp(fetch func(context.Context) (int64, error)) {
	c.sig.mu.Lock()
	c.sig.fetch = fetch
	c.sig.mu.Unlock()
}

// signatureTimestamp asks for a new one each hour; a failed ask keeps the last one for a minute, so a slow token
// service delays one page and not every page.
func (c *Client) signatureTimestamp(ctx context.Context) int64 {
	s := &c.sig
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fetch == nil || s.value != 0 && time.Since(s.at) < time.Hour || time.Since(s.failedAt) < time.Minute {
		return s.value
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if v, err := s.fetch(ctx); err == nil && v > 0 {
		s.value, s.at = v, time.Now()
	} else {
		s.failedAt = time.Now()
	}
	return s.value
}
