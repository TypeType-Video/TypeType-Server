package api

import (
	"context"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

type shortsSource int

const (
	fromTags shortsSource = iota
	fromSearch
	fromChannels
	fromPlayer
	fromCards
	sources
)

// budget is what an hour allows to the sources that share it.
type budget int

const (
	ofAsks budget = iota
	ofFeeds
	budgets
)

func (from shortsSource) budget() (budget, int) {
	if from == fromChannels {
		return ofFeeds, feedsPerHour
	}
	return ofAsks, asksPerHour
}

// allowed counts the requests of the whole server against its hour, and none goes to a source that refuses.
func (b *shortsShelves) allowed(from shortsSource, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Before(b.resting[from]) {
		return false
	}
	if now.Sub(b.hour) >= time.Hour {
		b.hour, b.asked = now, [budgets]int{}
	}
	shared, most := from.budget()
	if b.asked[shared] >= most {
		return false
	}
	b.asked[shared]++
	return true
}

func (b *shortsShelves) failed(from shortsSource, err error) {
	b.s.Log.Warn("shorts source failed", "source", int(from), "err", err)
	m := err.Error()
	if strings.Contains(m, " 403 ") || strings.Contains(m, " 429 ") {
		b.mu.Lock()
		b.resting[from] = time.Now().Add(neighboursRest)
		b.mu.Unlock()
	}
}

func isChannel(name string) bool { return strings.HasPrefix(name, "https://") }

// load asks YouTube for a shelf, or for the page after what it holds. False when nothing came.
func (b *shortsShelves) load(ctx context.Context, name string, before storedShelf, more bool) (storedShelf, bool) {
	// The spread keeps the shelves of a restart from all falling due together.
	after := storedShelf{Until: time.Now().Add(shelfTTL + time.Duration(rand.Int64N(int64(shelfTTL/4)))).UnixMilli(), Next: before.Next}
	var items []youtube.VideoItem
	switch {
	case isChannel(name):
		if !b.allowed(fromChannels, time.Now()) {
			return before, false
		}
		got, err := b.s.YT.NewestShorts(ctx, name)
		if err != nil {
			b.failed(fromChannels, err)
			return before, false
		}
		items = got
	case more:
		got, next, ok := b.tagged(ctx, name, before.Next)
		if !ok {
			return before, false
		}
		after.Until, after.Next = before.Until, next
		items = append(slices.Clone(before.Items), got...)
	default:
		got, next, ok := b.tagged(ctx, name, "")
		if !ok || len(got) == 0 {
			if got, ok = b.searched(ctx, name); !ok {
				return before, false
			}
		}
		if before.Next == "" {
			after.Next = next
		}
		items = got
	}
	if !more {
		items = append(items, before.Items...)
	}
	known := map[string]bool{}
	for _, v := range items {
		if !known[v.URL] && len(after.Items) < shelfDeepest {
			known[v.URL], after.Items = true, append(after.Items, v)
		}
	}
	// Some tags repeat themselves without end.
	if more && len(after.Items) == len(before.Items) {
		after.Next = ""
	}
	return after, true
}

func (b *shortsShelves) tagged(ctx context.Context, name, page string) ([]youtube.VideoItem, string, bool) {
	if !b.allowed(fromTags, time.Now()) {
		return nil, "", false
	}
	items, next, err := b.s.YT.ShortsTagged(ctx, name, page)
	if err != nil {
		b.failed(fromTags, err)
		return nil, "", false
	}
	return b.named(ctx, items), next, true
}

func (b *shortsShelves) searched(ctx context.Context, name string) ([]youtube.VideoItem, bool) {
	if !b.allowed(fromSearch, time.Now()) {
		return nil, false
	}
	items, err := b.s.YT.SearchShorts(ctx, name)
	if err != nil {
		b.failed(fromSearch, err)
		return nil, false
	}
	return b.named(ctx, items), true
}

// named adds what the pages leave out: the title, the name of the channel and the length. A Short without a title is
// dropped.
func (b *shortsShelves) named(ctx context.Context, items []youtube.VideoItem) []youtube.VideoItem {
	ids := make([]string, len(items))
	for i, v := range items {
		ids[i] = store.VideoID(v.URL)
	}
	cards := map[string]youtube.VideoItem{}
	for _, v := range b.cards(ctx, ids) {
		cards[v.URL] = v
	}
	out := items[:0]
	for _, v := range items {
		if c, ok := cards[v.URL]; ok {
			v.Title, v.UploaderName, v.UploaderURL, v.Duration = c.Title, c.UploaderName, c.UploaderURL, c.Duration
		}
		if v.Title != "" {
			out = append(out, v)
		}
	}
	return out
}

// cards reads what YouTube says of these Shorts, fifty at a time.
func (b *shortsShelves) cards(ctx context.Context, ids []string) []youtube.VideoItem {
	var out []youtube.VideoItem
	for some := range slices.Chunk(ids, 50) {
		if !b.allowed(fromCards, time.Now()) {
			break
		}
		got, err := b.s.YT.ShortCards(ctx, some)
		if err != nil {
			b.failed(fromCards, err)
			break
		}
		out = append(out, got...)
	}
	return out
}
