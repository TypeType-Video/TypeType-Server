package api

import (
	"errors"
	"sync"
	"time"

	"typetype.dev/server/internal/bilibili"
)

const (
	refusalsBeforeHold = 3
	holdAfterRefusals  = 30 * time.Second
	previewsPerWindow  = 60
	previewWindow      = 5 * time.Minute
)

// biliGuard keeps Bilibili from closing on the whole server. Its risk control refused every visitor for seven minutes
// after about 125 videos in five, most of them prepared for a pointer resting on a card, and lasted as long as they
// kept being asked. So the videos prepared in advance have a budget, a video someone opens never does, and after a few
// refusals in a row nobody asks for a moment.
type biliGuard struct {
	mu       sync.Mutex
	refusals int
	until    time.Time
	previews []time.Time
}

func (g *biliGuard) allowPreview(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for len(g.previews) > 0 && now.Sub(g.previews[0]) >= previewWindow {
		g.previews = g.previews[1:]
	}
	if len(g.previews) >= previewsPerWindow || now.Before(g.until) {
		return false
	}
	g.previews = append(g.previews, now)
	return true
}

func (g *biliGuard) holding(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return now.Before(g.until)
}

func (g *biliGuard) answered(err error, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !errors.Is(err, bilibili.ErrRiskControl) {
		if err == nil {
			g.refusals = 0
		}
		return
	}
	if g.refusals++; g.refusals >= refusalsBeforeHold {
		g.until = now.Add(holdAfterRefusals)
	}
}
