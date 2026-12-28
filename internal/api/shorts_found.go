package api

import (
	"context"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

const (
	foundKey   = "shorts:found:v1"
	foundEvery = 15 * time.Minute
	// foundSoon is the pace while a page comes out short.
	foundSoon = time.Minute
	foundKept = 600
	foundTTL  = 48 * time.Hour
	// Each round starts anew for anyone twice, then follows Shorts found before.
	foundStarts  = 2
	foundFollows = 3
	// foundGain is that of the first of a shelf: what YouTube itself chose to play is liked more than what a hashtag
	// brings.
	foundGain = 1
)

// foundShort is a Short YouTube plays to anyone, with no subject known.
type foundShort struct {
	Video youtube.VideoItem `json:"v"`
	At    int64             `json:"a"`
}

// found are the Shorts YouTube showed to anyone these two days, a few more every quarter of an hour while someone
// watches. The channel closes when the round under way is over, and is nil without one.
func (b *shortsShelves) found(ctx context.Context, every time.Duration) ([]recommend.ShortCandidate, <-chan struct{}) {
	l, known := b.read.Get(foundKey)
	if !known || time.Now().After(l.until) {
		l = b.keepFound(b.storedFound(ctx))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	done, busy := b.loading[foundKey]
	if !busy && time.Since(b.foundAt) >= every {
		b.foundAt = time.Now()
		done = make(chan struct{})
		b.loading[foundKey] = done
		go func() {
			b.findMore()
			b.mu.Lock()
			delete(b.loading, foundKey)
			b.mu.Unlock()
			close(done)
		}()
	}
	return l.shorts, done
}

// mayFind tells whether the next round can bring Shorts: an app told that nothing is left would stop there.
func (b *shortsShelves) mayFind(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !now.Before(b.resting[fromPlayer]) && !now.Before(b.resting[fromCards]) && (b.asked[ofAsks] < asksPerHour || now.Sub(b.hour) >= time.Hour)
}

func (b *shortsShelves) storedFound(ctx context.Context) []foundShort {
	var kept []foundShort
	if raw, ok, err := b.s.Cache.Get(ctx, foundKey); err == nil && ok {
		unpack(raw, &kept)
	}
	return kept
}

func (b *shortsShelves) keepFound(kept []foundShort) shelf {
	items := make([]youtube.VideoItem, len(kept))
	for i, f := range kept {
		items[i] = f.Video
	}
	l := shelf{shorts: readShelf(items, "", func(int) float64 { return foundGain }), until: time.Now().Add(shelfInMemory)}
	b.read.Put(foundKey, l)
	return l
}

// findMore never follows a Short because someone watched it: what it asks tells nothing about anyone.
func (b *shortsShelves) findMore() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	kept := b.storedFound(ctx)
	asks := make([]func(context.Context) ([]string, error), 0, foundStarts+foundFollows)
	starts := foundStarts
	if len(kept) == 0 {
		starts += foundFollows
	}
	for range starts {
		asks = append(asks, b.s.YT.ShortsForAnyone)
	}
	for range min(foundFollows, len(kept)) {
		id := store.VideoID(kept[rand.IntN(len(kept))].Video.URL)
		asks = append(asks, func(ctx context.Context) ([]string, error) { return b.s.YT.ShortsAfter(ctx, id) })
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var ids []string
	for _, ask := range asks {
		if !b.allowed(fromPlayer, time.Now()) {
			break
		}
		wg.Go(func() {
			got, err := ask(ctx)
			if err != nil {
				b.failed(fromPlayer, err)
				return
			}
			mu.Lock()
			ids = append(ids, got...)
			mu.Unlock()
		})
	}
	wg.Wait()
	slices.Sort(ids)
	cards := b.cards(ctx, slices.Compact(ids))
	if len(cards) == 0 {
		return
	}
	now, seen := time.Now().UnixMilli(), map[string]bool{}
	all := make([]foundShort, 0, len(kept)+len(cards))
	for _, v := range cards {
		all, seen[v.URL] = append(all, foundShort{v, now}), true
	}
	for _, f := range kept {
		if !seen[f.Video.URL] && now-f.At < foundTTL.Milliseconds() && len(all) < foundKept {
			all = append(all, f)
		}
	}
	if raw, err := pack(all); err == nil {
		b.s.Cache.Set(ctx, foundKey, raw, foundTTL)
	}
	b.keepFound(all)
}
