package recommend

import (
	"sort"
	"strings"
)

// LikedSubjects are up to n subjects and words worth searching Shorts for, the most liked first.
func (t *ShortsTaste) LikedSubjects(n int, now int64) []string {
	type subject struct {
		name string
		at   float64
	}
	var all []subject
	bound := t.bound(now)
	for name := range t.Words {
		if v := t.liked(t.Words, name, now); v >= 0.45 && len(name) >= 4 {
			if pair, ok := bound[name]; ok {
				name = pair
			}
			all = append(all, subject{name, v})
		}
	}
	for name := range t.Subjects {
		if v := t.liked(t.Subjects, name, now); v >= 0.3 {
			all = append(all, subject{name, v + 0.2})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].at > all[j].at || all[i].at == all[j].at && all[i].name < all[j].name
	})
	var out []string
	taken := map[string]bool{}
	for _, s := range all {
		if len(out) < n && !taken[s.name] {
			taken[s.name] = true
			out = append(out, s.name)
		}
	}
	return out
}

// LikedBefore are the liked subjects and words that the viewings still kept do not say themselves.
func (t *ShortsTaste) LikedBefore(n int, now int64) []string {
	told := map[string]bool{}
	for _, w := range t.Last {
		told[w.Subject] = true
		ws := shortWords(w.Title)
		for _, name := range append(pairsOf(ws), ws...) {
			told[name] = true
		}
	}
	var out []string
	for _, name := range t.LikedSubjects(len(t.Words)+len(t.Subjects), now) {
		if !told[name] && len(out) < n {
			out = append(out, name)
		}
	}
	return out
}

// LikedChannels are up to n channels whose Shorts were liked, the most liked first.
func (t *ShortsTaste) LikedChannels(n int, now int64) []string {
	return t.channelsLiked(n, 0.45, now, nil)
}

// ChannelsLikedBefore are the liked channels that none of the viewings still kept comes from.
func (t *ShortsTaste) ChannelsLikedBefore(n int, now int64) []string {
	told := map[string]bool{}
	for _, w := range t.Last {
		told[w.Channel] = true
	}
	return t.channelsLiked(n, 0.1, now, told)
}

func (t *ShortsTaste) channelsLiked(n int, least float64, now int64, but map[string]bool) []string {
	var out []string
	for name := range t.Channels {
		if !but[name] && t.liked(t.Channels, name, now) >= least && strings.Contains(name, "youtube.com/") {
			out = append(out, name)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := t.liked(t.Channels, out[i], now), t.liked(t.Channels, out[j], now)
		return a > b || a == b && out[i] < out[j]
	})
	return out[:min(n, len(out))]
}
