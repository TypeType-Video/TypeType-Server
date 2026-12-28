package recommend

import (
	"hash/fnv"
	"math"
	"sort"
	"strings"
)

// ShortWatch is what someone did with one Short. Watched counts every loop, in seconds.
type ShortWatch struct {
	URL, Title, ChannelURL, Subject string
	Duration, Watched               float64
	Refused                         bool
	At                              int64
}

// weight is how much a word or a channel is liked: Fast fades with the Shorts seen since, Slow with the days.
type weight struct {
	Slow float64 `json:"s"`
	Fast float64 `json:"f"`
	At   int64   `json:"a"`
	Turn int     `json:"n"`
}

// ShortsTaste is what the Shorts of one person taught, small enough to be read and written whole.
type ShortsTaste struct {
	Words    map[string]weight `json:"w"`
	Channels map[string]weight `json:"c"`
	Subjects map[string]weight `json:"t"`
	// Languages counts the liked titles in each language.
	Languages map[string]int `json:"g,omitempty"`
	// Usual is, per length, the share of a Short this person plays, as a sum and a count.
	Usual [4][2]float64 `json:"u"`
	Turn  int           `json:"n"`
	Seen  []uint32      `json:"v"`
	// New are the Shorts seen since this was read; the server keeps them all, Seen only the last ones.
	New []uint32 `json:"-"`
	// Last are the viewings themselves, kept only for the recommender to choose from.
	Last []KeptWatch `json:"l,omitempty"`
}

// KeptWatch is a viewing without its address: its key is enough to leave out what the person excluded.
type KeptWatch struct {
	Key      uint32  `json:"k"`
	Title    string  `json:"t"`
	Channel  string  `json:"c"`
	Subject  string  `json:"s,omitempty"`
	Duration float64 `json:"d"`
	Watched  float64 `json:"w"`
	Refused  bool    `json:"r,omitempty"`
	At       int64   `json:"a"`
}

const (
	glance   = 2.0
	refusal  = -2.0
	fastFade = 0.94
	// fastMost lets a subject liked for an hour go away after two or three Shorts skipped.
	fastMost = 1.4
	// slowMost keeps the past weeks from outweighing what is skipped now.
	slowMost = 3.0
	// skipCounts weighs a skip more than a viewing: it is rarer and says more. With a month of memory instead
	// of a week, it foretold viewings better (2026-12-28).
	skipCounts   = 2.0
	slowHalfLife = 30 * 24 * 3600 * 1000
	keptWords    = 400
	keptChannels = 200
	keptSeen     = 4000
	keptLast     = 300
	keptTitle    = 120
	titleWords   = 10
	usualPrior   = 6
)

// usualShare is the share of a Short that people play before any is known, per length: 15 s, 30 s, a minute, longer.
var usualShare = [4]float64{0.95, 0.75, 0.55, 0.35}

func lengthOf(seconds float64) int {
	switch {
	case seconds <= 15:
		return 0
	case seconds <= 30:
		return 1
	case seconds <= 60:
		return 2
	}
	return 3
}

func NewShortsTaste() *ShortsTaste {
	return &ShortsTaste{Words: map[string]weight{}, Channels: map[string]weight{}, Subjects: map[string]weight{}}
}

// ShortKey names a Short in the list of those seen.
func ShortKey(url string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(SeenKey(url)))
	return h.Sum32()
}

// liking says, from -0.5 to 1, what a viewing tells: the share played against what the same person usually plays of
// Shorts that long, because playing 15 seconds whole says less than playing a minute whole.
func (t *ShortsTaste) liking(w ShortWatch) float64 {
	switch {
	case w.Refused:
		return refusal
	case w.Watched <= 0 || w.Duration <= 0:
		return 0
	}
	share := min(w.Watched/w.Duration, 2)
	if w.Watched < glance && share < 0.5 {
		return -0.5
	}
	l := lengthOf(w.Duration)
	usual := (usualShare[l]*usualPrior + t.Usual[l][0]) / (usualPrior + t.Usual[l][1])
	if share >= usual {
		return min(1, 0.3+0.7*(share-usual)/max(0.25, 1-usual/2))
	}
	return max(-0.4, 0.3-0.7*(usual-share)/usual)
}

// Learn takes one viewing in.
func (t *ShortsTaste) Learn(w ShortWatch) {
	if w.URL == "" {
		return
	}
	if w.Watched > 0 || w.Refused {
		t.see(ShortKey(w.URL))
	}
	gain := t.liking(w)
	if gain == 0 {
		return
	}
	if gain < 0 && !w.Refused {
		gain *= skipCounts
	}
	t.Turn++
	if l := lengthOf(w.Duration); !w.Refused && w.Watched >= glance {
		t.Usual[l][0] += min(w.Watched/w.Duration, 1)
		t.Usual[l][1]++
	}
	if language := languageOf(w.Title); gain > 0 && language != "" {
		if t.Languages == nil {
			t.Languages = map[string]int{}
		}
		t.Languages[language]++
	}
	// A title full of words says less with each of them.
	ws := shortWords(w.Title)
	share := gain / math.Sqrt(math.Max(1, float64(len(ws))/3))
	for _, word := range ws {
		t.add(t.Words, word, share, w.At)
	}
	if w.ChannelURL != "" {
		t.add(t.Channels, w.ChannelURL, gain, w.At)
	}
	if w.Subject != "" {
		t.add(t.Subjects, w.Subject, gain, w.At)
	}
	trim(t.Words, keptWords)
	trim(t.Channels, keptChannels)
	trim(t.Subjects, keptChannels)
}

// Keep adds viewings to the last ones, the oldest leaving first.
func (t *ShortsTaste) Keep(watches []ShortWatch) {
	for _, w := range watches {
		if w.Duration <= 0 || w.Watched <= 0 && !w.Refused {
			continue
		}
		title := []rune(w.Title)
		t.Last = append(t.Last, KeptWatch{Key: ShortKey(w.URL), Title: string(title[:min(len(title), keptTitle)]), Channel: w.ChannelURL,
			Subject: w.Subject, Duration: math.Round(w.Duration*10) / 10, Watched: math.Round(w.Watched*10) / 10, Refused: w.Refused, At: w.At})
	}
	t.Last = append([]KeptWatch(nil), last(t.Last, keptLast)...)
}

// hint is what a finished video says of the Shorts someone may like: little, since both tastes differ.
const hint = 0.15

func (t *ShortsTaste) Hint(title, channel string, at int64) {
	for _, word := range shortWords(title) {
		t.add(t.Words, word, hint, at)
	}
	if channel != "" {
		t.add(t.Channels, channel, 2*hint, at)
	}
}

func (t *ShortsTaste) see(key uint32) {
	t.Seen = append(t.Seen, key)
	t.New = append(t.New, key)
	if len(t.Seen) > keptSeen {
		t.New = append(t.New, t.Seen[:len(t.Seen)-keptSeen]...)
		t.Seen = append([]uint32(nil), t.Seen[len(t.Seen)-keptSeen:]...)
	}
}

func (t *ShortsTaste) add(to map[string]weight, name string, gain float64, at int64) {
	w := to[name]
	w.Slow = max(-slowMost, min(t.slow(w, at)+gain, slowMost))
	w.Fast = max(-fastMost, min(t.fast(w)+gain, fastMost))
	w.At, w.Turn = max(at, w.At), t.Turn
	to[name] = w
}

func (t *ShortsTaste) fast(w weight) float64 {
	return w.Fast * math.Pow(fastFade, float64(t.Turn-w.Turn))
}

func (t *ShortsTaste) slow(w weight, now int64) float64 {
	return w.Slow * math.Exp2(-float64(max(0, now-w.At))/slowHalfLife)
}

// liked is how a word or a channel weighs now, from -1 to 1: the session counts most, the past weeks stay behind it.
func (t *ShortsTaste) liked(in map[string]weight, name string, now int64) float64 {
	w, ok := in[name]
	if !ok {
		return 0
	}
	return math.Tanh(0.9*t.fast(w) + 0.25*t.slow(w, now))
}

func trim(m map[string]weight, keep int) {
	if len(m) <= keep+keep/4 {
		return
	}
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	size := func(n string) float64 {
		return math.Max(math.Abs(m[n].Slow), math.Abs(m[n].Fast)) + float64(m[n].Turn)/1e6
	}
	sort.Slice(names, func(i, j int) bool { return size(names[i]) > size(names[j]) })
	for _, n := range names[keep:] {
		delete(m, n)
	}
}

// commonTags are the words Shorts carry whatever they show.
var commonTags = map[string]bool{"short": true, "shorts": true, "youtubeshorts": true, "ytshorts": true, "shortsfeed": true, "shortvideo": true,
	"viral": true, "viralvideo": true, "viralshorts": true, "fyp": true, "foryou": true, "foryoupage": true, "trending": true, "trend": true,
	"reels": true, "tiktok": true, "youtube": true, "video": true, "videos": true, "subscribe": true, "part": true, "wait": true, "end": true,
	"you": true, "are": true, "not": true, "was": true, "but": true, "his": true, "her": true, "she": true, "they": true, "will": true,
	"can": true, "just": true, "like": true, "have": true, "has": true, "get": true, "why": true, "who": true, "did": true, "all": true,
	"out": true, "one": true, "when": true, "pov": true, "day": true, "new": true, "best": true, "most": true, "ever": true}

func allDigits(w string) bool { return strings.Trim(w, "0123456789") == "" }

func shortWords(title string) []string {
	var out []string
	for _, w := range words(title) {
		if !commonTags[w] && !allDigits(w) && len(out) < titleWords {
			out = append(out, w)
		}
	}
	return out
}

// LikedSubjects are up to n subjects and words worth searching Shorts for, the most liked first.
func (t *ShortsTaste) LikedSubjects(n int, now int64) []string {
	type subject struct {
		name string
		at   float64
	}
	var all []subject
	for name := range t.Words {
		if v := t.liked(t.Words, name, now); v >= 0.45 && len(name) >= 4 {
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
		for _, word := range shortWords(w.Title) {
			told[word] = true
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
	var out []string
	for name := range t.Channels {
		if t.liked(t.Channels, name, now) >= 0.45 && strings.Contains(name, "youtube.com/") {
			out = append(out, name)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := t.liked(t.Channels, out[i], now), t.liked(t.Channels, out[j], now)
		return a > b || a == b && out[i] < out[j]
	})
	return out[:min(n, len(out))]
}
