package api

import (
	"cmp"
	"context"
	"errors"
	"math"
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
	fromThisWeek
	fromChannels
	fromPlayer
	fromCards
	fromNext
	sources
)

// budget is what an hour allows to the sources that share it.
type budget int

const (
	ofAsks budget = iota
	ofFeeds
	ofSearches
	ofNext
	budgets
)

func (from shortsSource) budget() (budget, int) {
	switch from {
	case fromChannels:
		return ofFeeds, feedsPerHour
	case fromThisWeek:
		return ofSearches, searchesPerHour
	case fromNext:
		return ofNext, nextPerHour
	}
	return ofAsks, asksPerHour
}

// door is what YouTube closes when it refuses a source: the search is one, whatever the age asked for.
func (from shortsSource) door() shortsSource {
	if from == fromThisWeek {
		return fromSearch
	}
	return from
}

// nameless is a source that gives IDs alone, of no use while YouTube refuses the cards.
func (from shortsSource) nameless() bool {
	return from == fromTags || from == fromPlayer || from == fromNext
}

// allowed counts the requests of the whole server against its hour, and none goes to a source that refuses.
func (b *shortsShelves) allowed(from shortsSource, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Before(b.resting[from.door()]) || from.nameless() && now.Before(b.resting[fromCards]) {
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
	if errors.Is(err, youtube.ErrTired) || strings.Contains(m, " 403 ") || strings.Contains(m, " 429 ") || strings.Contains(m, "ENHANCE_YOUR_CALM") {
		b.mu.Lock()
		b.resting[from.door()] = time.Now().Add(neighboursRest)
		b.mu.Unlock()
	}
}

func isChannel(name string) bool { return strings.HasPrefix(name, "https://") }

// nextTo names the shelf of what YouTube plays after the newest Short of a channel.
func nextTo(channel string) string { return "next to " + channel }

func isNext(name string) bool { return strings.HasPrefix(name, nextTo("https://")) }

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
		items = append(got, before.Items...)
	case isNext(name):
		got := b.nextOf(ctx, strings.TrimPrefix(name, nextTo("")))
		if len(got) == 0 {
			return before, false
		}
		items = append(got, before.Items...)
	case more:
		got, next, ok := b.pageOf(ctx, name, before.Next)
		if !ok {
			return before, false
		}
		after.Until, after.Next = before.Until, next
		items = append(slices.Clone(before.Items), watched(got, time.Now())...)
	default:
		fresh := b.thisWeek(ctx, name)
		next := firstPage
		if len(fresh) < enoughThisWeek || slices.Contains(shortsSubjects, name) {
			got, following, ok := b.pageOf(ctx, name, firstPage)
			if !ok && len(fresh) == 0 {
				return before, false
			}
			fresh, next = alternate(fresh, got), following
		}
		if before.Next == "" {
			after.Next = next
		}
		// What came the day it was made and was not found again since has not been watched.
		items = watched(append(fresh, before.Items...), time.Now())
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

// nextOf follows what the channel published, never what someone watched. It brings three times as many channels people come
// to like as the subjects do.
func (b *shortsShelves) nextOf(ctx context.Context, channel string) []youtube.VideoItem {
	newest := b.at(ctx, channel).shorts
	if len(newest) == 0 || !b.allowed(fromNext, time.Now()) {
		return nil
	}
	ids, err := b.s.YT.ShortsAfter(ctx, store.VideoID(newest[0].Video.URL))
	if err != nil {
		b.failed(fromNext, err)
		return nil
	}
	return b.cards(ctx, ids)
}

// pageOf reads a page of the hashtag, or a search when there is no such hashtag.
func (b *shortsShelves) pageOf(ctx context.Context, name, page string) ([]youtube.VideoItem, string, bool) {
	if page != firstPage {
		return b.tagged(ctx, name, page)
	}
	got, next, ok := b.tagged(ctx, name, "")
	if !ok || len(got) == 0 {
		got, ok = b.searched(ctx, name)
	}
	return got, next, ok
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
	got := b.named(ctx, items)
	return got, next, len(got) > 0 || len(items) == 0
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

// thisWeek is what the pages of a hashtag lack: half of their Shorts are more than a month old.
func (b *shortsShelves) thisWeek(ctx context.Context, name string) []youtube.VideoItem {
	if !b.allowed(fromThisWeek, time.Now()) {
		return nil
	}
	items, err := b.s.YT.ShortsThisWeek(ctx, name)
	if err != nil {
		b.failed(fromThisWeek, err)
		return nil
	}
	now := time.Now()
	return slices.DeleteFunc(b.named(ctx, items), func(v youtube.VideoItem) bool { return !watchedEnough(v, now) })
}

// viewsByAge is how much nine in ten of the Shorts YouTube plays from new channels were watched at least, by their age: it
// bets on one hardly seen the day it comes out, never on one hardly seen in a month.
var viewsByAge = []ageViews{{1, 100}, {2, 1_000}, {7, 10_000}, {60, 100_000}, {math.MaxInt, 300_000}}

const viewsWithoutAge = 10_000

type ageViews struct {
	days  int
	views int64
}

func watchedEnough(v youtube.VideoItem, now time.Time) bool {
	least := int64(viewsWithoutAge)
	if v.Uploaded > 0 {
		days := int(now.Sub(time.UnixMilli(v.Uploaded)).Hours() / 24)
		least = viewsByAge[slices.IndexFunc(viewsByAge, func(of ageViews) bool { return days < of.days })].views
	}
	return v.ViewCount < 0 || v.ViewCount >= least
}

// watched leaves out what people did not watch for its age. A subject few care about keeps its most watched ones.
func watched(items []youtube.VideoItem, now time.Time) []youtube.VideoItem {
	var good, rest []youtube.VideoItem
	for _, v := range items {
		if watchedEnough(v, now) {
			good = append(good, v)
		} else {
			rest = append(rest, v)
		}
	}
	slices.SortStableFunc(rest, func(a, b youtube.VideoItem) int { return cmp.Compare(b.ViewCount, a.ViewCount) })
	return append(good, rest[:min(max(enoughThisWeek-len(good), 0), len(rest))]...)
}

func alternate(one, other []youtube.VideoItem) []youtube.VideoItem {
	out := make([]youtube.VideoItem, 0, len(one)+len(other))
	for i := range max(len(one), len(other)) {
		if i < len(one) {
			out = append(out, one[i])
		}
		if i < len(other) {
			out = append(out, other[i])
		}
	}
	return out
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
