package recommend

import (
	"math"
	"slices"
	"sort"
	"time"
)

// Neighbours are the videos YouTube puts beside a seed, best first.
type Neighbours struct {
	Seed   Seed
	Videos []Video
}

// taster knows the words and channels of what the user watched.
type taster struct {
	words    map[string]float64
	channels map[string]int
}

func newTaster(history []Watched) taster {
	t := taster{map[string]float64{}, map[string]int{}}
	for _, w := range history {
		if w.abandoned() {
			continue
		}
		t.channels[w.ChannelURL]++
		for _, word := range words(w.Title) {
			t.words[word]++
		}
	}
	delete(t.channels, "")
	return t
}

// closeness is how much a title shares with the titles watched, from 0 to about 1; rare weighs a word down when many
// candidates have it.
func (t taster) closeness(title string, rare map[string]float64) float64 {
	ws := words(title)
	if len(ws) == 0 || len(t.words) == 0 {
		return 0
	}
	sum, all := 0.0, 0.0
	for _, w := range ws {
		r := rare[w]
		all += r
		if n := t.words[w]; n > 0 {
			sum += r * min(1, 0.4+0.2*n)
		}
	}
	if all == 0 {
		return 0
	}
	return sum / math.Sqrt(all*max(all, 3))
}

type candidate struct {
	Tagged
	score float64
	seeds []int
}

const (
	wordsWeight     = 1.2
	knownWeight     = 0.35
	freshWeight     = 0.15
	popularWeight   = 0.2
	seedRepeatMalus = 0.35
	longRecording   = 4 * 3600
)

// Discover ranks the neighbours of the seeds: videos beside several seeds, high in their lists, close to what is watched
// come first, and the seeds take turns so that one subject does not fill the page. popular only fills a short list.
func Discover(p *Profile, history []Watched, near []Neighbours, popular []Video, limit int, now time.Time) []Tagged {
	return discover(p, history, near, popular, limit, false, now)
}

// DiscoverShorts is Discover for the Shorts shown beside the seeds.
func DiscoverShorts(p *Profile, history []Watched, near []Neighbours, popular []Video, limit int, now time.Time) []Tagged {
	return discover(p, history, near, popular, limit, true, now)
}

func discover(p *Profile, history []Watched, near []Neighbours, popular []Video, limit int, shorts bool, now time.Time) []Tagged {
	taste := newTaster(history)
	by := map[string]*candidate{}
	var all []*candidate
	add := func(v Video, src Source, seed int, gain float64) {
		if v.URL == "" || v.IsShortFormContent != shorts || p.Subscriptions[v.UploaderURL] || aired(v) || p.drops(v) {
			return
		}
		c := by[v.URL]
		if c == nil {
			c = &candidate{Tagged: Tagged{Video: v, Source: src}}
			by[v.URL] = c
			all = append(all, c)
		}
		c.score += gain
		if seed >= 0 {
			c.seeds = append(c.seeds, seed)
		}
	}
	for i, n := range near {
		for rank, v := range n.Videos {
			add(v, n.Seed.Source, i, n.Seed.Weight/math.Sqrt(float64(rank+3)))
		}
	}
	if len(all) < limit/2 {
		for rank, v := range popular {
			if v.Duration < longRecording {
				add(v, Trending, -1, popularWeight/math.Sqrt(float64(rank+3)))
			}
		}
	}
	rare := rarity(all)
	for _, c := range all {
		c.score += wordsWeight*taste.closeness(c.Video.Title, rare) + p.taste(c.Video.UploaderURL) + freshWeight*recency(c.Video.Uploaded, now)
		if taste.channels[c.Video.UploaderURL] > 0 {
			c.score += knownWeight
		}
	}
	return inTurns(slices.DeleteFunc(all, func(c *candidate) bool { return c.score < 0 }), len(near), limit)
}

func rarity(all []*candidate) map[string]float64 {
	df := map[string]float64{}
	for _, c := range all {
		for _, w := range words(c.Video.Title) {
			df[w]++
		}
	}
	n := float64(len(all))
	for w, d := range df {
		df[w] = math.Log(1 + n/d)
	}
	return df
}

// inTurns takes the best candidate each time, a seed losing weight with each video it gave.
func inTurns(all []*candidate, seeds, limit int) []Tagged {
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	given := make([]float64, seeds)
	out := make([]Tagged, 0, min(limit, len(all)))
	for len(out) < limit && len(all) > 0 {
		best, bestScore := 0, math.Inf(-1)
		for i, c := range all {
			if c.score <= bestScore {
				break
			}
			tired := math.Inf(1)
			for _, s := range c.seeds {
				tired = min(tired, given[s])
			}
			if len(c.seeds) == 0 {
				tired = 0
			}
			if s := c.score / (1 + seedRepeatMalus*tired); s > bestScore {
				best, bestScore = i, s
			}
		}
		c := all[best]
		all = append(all[:best], all[best+1:]...)
		for _, s := range c.seeds {
			given[s] += 1 / float64(len(c.seeds))
		}
		out = append(out, c.Tagged)
	}
	return out
}
