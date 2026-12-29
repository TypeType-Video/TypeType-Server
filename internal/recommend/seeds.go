package recommend

import "sort"

// Watched is one line of the watch history, newest first in a list. Position is where the user stopped, 0 when unknown.
type Watched struct {
	URL, Title, ChannelURL string
	Duration, Position     int64
}

// abandoned is a video closed almost at once, which says nothing good about what the user likes.
func (w Watched) abandoned() bool {
	return w.Position > 0 && w.Position < 45 && w.Duration > 180
}

// Seed is a video whose neighbours on YouTube are worth proposing, and how much it says about the user.
type Seed struct {
	URL    string
	Weight float64
	Source Source
}

const (
	recentWeight   = 1.0
	olderWeight    = 0.7
	favoriteWeight = 0.8
	feedWeight     = 0.4
)

// Seeds picks up to n videos to start from, one per channel: half from what was just watched, then favorites and older
// history, which move with turn so that each new page explores something else, and subscriptions only to fill up.
func Seeds(history []Watched, favorites []string, feed []Video, n int, turn int64) []Seed {
	var out []Seed
	urls, channels := map[string]bool{}, map[string]bool{}
	add := func(url, channel string, weight float64, src Source) {
		if url == "" || urls[url] || channel != "" && channels[channel] || len(out) >= n {
			return
		}
		urls[url], channels[channel] = true, true
		out = append(out, Seed{URL: url, Weight: weight, Source: src})
	}
	var liked []Watched
	for _, w := range history {
		if !w.abandoned() {
			liked = append(liked, w)
		}
	}
	next := 0
	for ; next < len(liked) && len(out) < (n+1)/2; next++ {
		add(liked[next].URL, liked[next].ChannelURL, recentWeight, Theme)
	}
	for i, room := 0, max(1, n/5); i < min(room, len(favorites)); i++ {
		add(favorites[turned(turn*int64(room)+int64(i), len(favorites))], "", favoriteWeight, Exploration)
	}
	if older := liked[next:]; len(older) > 0 {
		// A step that does not divide the list spreads the picks over all of it, and none comes back before the others.
		step := int64(37)
		if len(older)%37 == 0 {
			step = 1
		}
		for i := range older {
			w := older[turned((turn*int64(n)+int64(i))*step, len(older))]
			add(w.URL, w.ChannelURL, olderWeight, Theme)
		}
	}
	for _, f := range favorites {
		add(f, "", favoriteWeight, Exploration)
	}
	for _, v := range feed {
		if !v.IsShortFormContent && !v.IsLive {
			add(v.URL, v.UploaderURL, feedWeight, Theme)
		}
	}
	return out
}

func turned(i int64, n int) int {
	m := i % int64(n)
	if m < 0 {
		m += int64(n)
	}
	return int(m)
}

// WatchedChannels are the n channels watched most, twice at least, among those not followed.
func WatchedChannels(history []Watched, followed map[string]bool, n int) []string {
	times := map[string]int{}
	var order []string
	for _, w := range history {
		if w.ChannelURL == "" || followed[w.ChannelURL] || w.abandoned() {
			continue
		}
		if times[w.ChannelURL]++; times[w.ChannelURL] == 2 {
			order = append(order, w.ChannelURL)
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return times[order[i]] > times[order[j]] })
	return order[:min(n, len(order))]
}
