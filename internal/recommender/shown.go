package recommender

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"time"
)

// ShownVideo is a video of the home pages a person opened lately: on how many of them it was, and how many were
// opened since the last one.
type ShownVideo struct {
	URL      string
	Times    int
	PagesAgo int
}

const (
	shownTTL = 14 * 24 * time.Hour
	maxShown = 500
)

type showing struct {
	Times int   `json:"n"`
	Page  int64 `json:"p"`
	At    int64 `json:"t"`
}

// Saw counts the videos of a page just sent, once however often that page is opened again. They are kept for
// fourteen days, so the recommender puts other videos before them.
func (p *PageStore) Saw(ctx context.Context, user string, builtAt int64, urls []string) {
	if len(urls) == 0 {
		return
	}
	now := p.now().UnixMilli()
	kept := p.showings(ctx, user)
	changed := false
	for _, u := range urls {
		if s := kept[u]; s.Page != builtAt {
			kept[u] = showing{Times: s.Times + 1, Page: builtAt, At: now}
			changed = true
		}
	}
	if !changed {
		return
	}
	if len(kept) > maxShown {
		order := make([]string, 0, len(kept))
		for u := range kept {
			order = append(order, u)
		}
		sort.Slice(order, func(i, j int) bool { return kept[order[i]].At > kept[order[j]].At })
		for _, u := range order[maxShown:] {
			delete(kept, u)
		}
	}
	if b, err := json.Marshal(kept); err == nil {
		p.cache.Set(ctx, shownKey(user), string(b), shownTTL)
	}
}

func (p *PageStore) Shown(ctx context.Context, user string) []ShownVideo {
	kept := p.showings(ctx, user)
	opened := map[int64]int64{}
	for _, s := range kept {
		opened[s.Page] = max(opened[s.Page], s.At)
	}
	pages := slices.Collect(maps.Keys(opened))
	sort.Slice(pages, func(i, j int) bool {
		a, b := pages[i], pages[j]
		return opened[a] > opened[b] || opened[a] == opened[b] && a > b
	})
	ago := map[int64]int{}
	for i, page := range pages {
		ago[page] = i
	}
	var out []ShownVideo
	for u, s := range kept {
		out = append(out, ShownVideo{u, s.Times, ago[s.Page]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].URL < out[j].URL })
	return out
}

func (p *PageStore) ForgetShown(ctx context.Context, user string) {
	p.cache.Delete(ctx, shownKey(user))
}

func (p *PageStore) showings(ctx context.Context, user string) map[string]showing {
	out := map[string]showing{}
	raw, ok, _ := p.cache.Get(ctx, shownKey(user))
	if !ok {
		return out
	}
	json.Unmarshal([]byte(raw), &out)
	oldest := p.now().Add(-shownTTL).UnixMilli()
	for u, s := range out {
		if s.At < oldest {
			delete(out, u)
		}
	}
	return out
}

func shownKey(user string) string { return "recommender:shown:v1:" + user }
