package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/bilibili"
	"typetype.dev/server/internal/niconico"
	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

// Neighbours are what YouTube puts beside a video. They are kept by video, never by viewer, and every video opened here
// brings them: a home page starts from answers already received and asks for a few more at most.
const (
	neighboursKey  = "neighbours:v1:"
	neighboursTTL  = 24 * time.Hour
	neighboursRest = 15 * time.Minute
	seedsPerHome   = 14
	asksPerHome    = 5
	parallelAsks   = 3
	providerSeeds  = 4
)

type neighbours struct {
	mu      sync.Mutex
	resting time.Time
}

// rest stops the requests of every home page once YouTube refuses one: the comments share the same limit.
func (n *neighbours) rest(now time.Time) {
	n.mu.Lock()
	n.resting = now.Add(neighboursRest)
	n.mu.Unlock()
}

func (n *neighbours) rests(now time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return now.Before(n.resting)
}

func (s *Server) keepNeighbours(ctx context.Context, id string, near youtube.Suggested) {
	if len(near.Videos) == 0 {
		return
	}
	if raw, err := pack(near); err == nil {
		s.Cache.Set(ctx, neighboursKey+id, raw, neighboursTTL)
	}
}

func (s *Server) keptNeighbours(ctx context.Context, id string) (youtube.Suggested, bool) {
	var near youtube.Suggested
	raw, ok, err := s.Cache.Get(ctx, neighboursKey+id)
	return near, err == nil && ok && unpack(raw, &near)
}

func (s *Server) askNeighbours(ctx context.Context, id string) (youtube.Suggested, bool) {
	if s.near.rests(time.Now()) {
		return youtube.Suggested{}, false
	}
	near, err := s.YT.Related(ctx, id)
	if err != nil {
		if errors.Is(err, youtube.ErrStatus) && (strings.Contains(err.Error(), " 403 ") || strings.Contains(err.Error(), " 429 ")) {
			s.near.rest(time.Now())
		}
		return youtube.Suggested{}, false
	}
	s.keepNeighbours(ctx, id, *near)
	return *near, true
}

// neighboursOf gives the neighbours of each seed, in the order of the seeds, asking YouTube for asks of them at most.
func (s *Server) neighboursOf(ctx context.Context, seeds []recommend.Seed, asks int) (videos, shorts []recommend.Neighbours) {
	found := make([]youtube.Suggested, len(seeds))
	ok := make([]bool, len(seeds))
	var wg sync.WaitGroup
	for i, seed := range seeds {
		wg.Go(func() { found[i], ok[i] = s.keptNeighbours(ctx, store.VideoID(seed.URL)) })
	}
	wg.Wait()
	slots := make(chan struct{}, parallelAsks)
	for i, seed := range seeds {
		if ok[i] || asks <= 0 {
			continue
		}
		asks--
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			found[i], ok[i] = s.askNeighbours(ctx, store.VideoID(seed.URL))
		})
	}
	wg.Wait()
	for i, seed := range seeds {
		if ok[i] {
			videos = append(videos, recommend.Neighbours{Seed: seed, Videos: found[i].Videos})
			shorts = append(shorts, recommend.Neighbours{Seed: seed, Videos: found[i].Shorts})
		}
	}
	return videos, shorts
}

// providerNeighbours is neighboursOf for Bilibili and NicoNico, whose answers the server already keeps by video.
func (s *Server) providerNeighbours(ctx context.Context, svc int, seeds []recommend.Seed) []recommend.Neighbours {
	seeds = seeds[:min(providerSeeds, len(seeds))]
	found := make([]recommend.Neighbours, len(seeds))
	var wg sync.WaitGroup
	for i, seed := range seeds {
		wg.Go(func() {
			found[i].Seed = seed
			switch svc {
			case 5:
				found[i].Videos = s.bilibiliRelated(ctx, bilibili.BVID(seed.URL))
			case 6:
				found[i].Videos = s.niconicoRelated(ctx, niconico.IDRe.FindString(seed.URL))
			}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(found, func(n recommend.Neighbours) bool { return len(n.Videos) == 0 })
}
