package api

import (
	"context"
	"math/rand/v2"
	"slices"

	"typetype.dev/server/internal/recommend"
)

// shortsSubjects are what a Shorts feed draws from before it knows someone, and what it keeps exploring afterwards.
var shortsSubjects = []string{"science", "music", "cooking", "gaming", "travel", "technology", "comedy", "nature", "diy", "animation",
	"football", "basketball", "cars", "motorcycle", "woodworking", "art", "history", "space", "cats", "dogs", "wildlife", "fitness",
	"dance", "magic", "chess", "street food", "fashion", "farming", "aviation", "engineering", "guitar", "movies", "anime", "skateboarding",
	"fishing", "photography", "architecture", "satisfying", "camping", "extreme sports"}

// gather collects the shelves at hand, those of what the person likes first, and has a few filled that are missing, old,
// or nearly all seen. It waits only when there would be next to nothing to show.
func (b *shortsShelves) gather(ctx context.Context, liked []string, seen map[uint32]bool) []recommend.ShortCandidate {
	var out []recommend.ShortCandidate
	type order struct {
		name string
		more bool
	}
	var empty, low, old []order
	names := append(append([]string(nil), liked...), shuffledSubjects()[:drawnSubjects]...)
	for i := 0; i < len(names); i++ {
		name := names[i]
		l := b.at(ctx, name)
		if isChannel(name) && len(l.shorts) > 0 {
			names = append(names, nextTo(name))
		}
		left := 0
		for _, c := range l.shorts {
			if !seen[c.Key] {
				out = append(out, c)
				left++
			}
		}
		switch {
		case l.stale && len(l.shorts) == 0:
			empty = append(empty, order{name, false})
		case left < shelfLow && l.deeper:
			low = append(low, order{name, true})
		case l.stale:
			old = append(old, order{name, false})
		}
	}
	found, finding := b.found(ctx, foundEvery)
	out = append(out, found...)
	poor := len(out) < fewShorts
	asks, feeds, nexts := asksAtOnce, feedsAtOnce, nextAtOnce
	waiting := []<-chan struct{}{}
	for _, o := range slices.Concat(empty, low, old) {
		left := &asks
		switch {
		case isChannel(o.name):
			left = &feeds
		case isNext(o.name):
			left = &nexts
		}
		if *left > 0 {
			*left--
			waiting = append(waiting, b.fill(o.name, o.more))
		}
	}
	if !poor {
		return out
	}
	if finding != nil {
		waiting = append(waiting, finding)
	}
	wait, cancel := context.WithTimeout(ctx, shelvesPatience)
	defer cancel()
	for _, done := range waiting {
		select {
		case <-done:
		case <-wait.Done():
		}
	}
	out = out[:0]
	for _, name := range slices.Concat(liked, shortsSubjects, []string{foundKey}) {
		if l, ok := b.read.Get(name); ok {
			out = append(out, l.shorts...)
		}
	}
	return out
}

// atHand are the subjects read lately that a page did not draw: nothing is asked for them.
func (b *shortsShelves) atHand(drawn []recommend.ShortCandidate) []recommend.ShortCandidate {
	there := map[string]bool{}
	for _, c := range drawn {
		there[c.Subject] = true
	}
	var out []recommend.ShortCandidate
	for _, name := range shortsSubjects {
		if l, ok := b.read.Get(name); ok && !there[name] {
			out = append(out, l.shorts...)
		}
	}
	return out
}

// about finds what the shelves in memory say of these Shorts, by key. The subject matters most: the app does not know it.
func (b *shortsShelves) about(urls []string) map[uint32]recommend.ShortCandidate {
	wanted := map[uint32]bool{}
	for _, u := range urls {
		wanted[recommend.ShortKey(u)] = true
	}
	out := map[uint32]recommend.ShortCandidate{}
	if len(wanted) == 0 {
		return out
	}
	for _, l := range b.read.Values() {
		for _, c := range l.shorts {
			if wanted[c.Key] && out[c.Key].Subject == "" {
				out[c.Key] = c
			}
		}
	}
	return out
}

// busy tells whether more Shorts are on their way.
func (b *shortsShelves) busy() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.loading) > 0
}

// bare is whether no shelf holds a Short.
func (b *shortsShelves) bare() bool {
	return !slices.ContainsFunc(b.read.Values(), func(l shelf) bool { return len(l.shorts) > 0 })
}

func shuffledSubjects() []string {
	out := append([]string(nil), shortsSubjects...)
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}
