package recommend

import (
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"time"
	"unicode"
)

// ShortCandidate is a Short that may come next, and what brought it: a subject searched for, or a source.
type ShortCandidate struct {
	Video   Video
	Source  Source
	Subject string
	// Gain is what its source already says of it, from 0 to about 1.
	Gain float64
	// Key is ShortKey of its address.
	Key uint32

	words []string
	title string
}

// NewShortCandidate reads the title once: the same Shorts are ranked again on every page.
func NewShortCandidate(v Video, src Source, subject string, gain float64) ShortCandidate {
	return ShortCandidate{Video: v, Source: src, Subject: subject, Gain: gain, words: shortWords(v.Title), title: semanticKey(v.Title), Key: ShortKey(v.URL)}
}

// ShortsVisit is what the choice knows of the visit under way.
type ShortsVisit struct {
	// Served are the Shorts already given, the last ones last.
	Served []uint32
	// Recent are the last ones given, to keep channels and subjects apart from one page to the next.
	Recent []ShortCandidate
	First  bool
	Rand   *rand.Rand
}

const (
	exploreEvery  = 5
	subsPerTen    = 1
	channelGap    = 12
	subjectWindow = 10
	// Someone gets tired of a channel that comes back at once, not of a subject other channels go on with.
	subjectMost   = 6
	surprise      = 0.05
	lookedAt      = 150
	foreignMalus  = 0.5
	namelessMalus = 0.2
	// languagesKnown is how many liked titles tell the languages of someone.
	languagesKnown = 4
	followedBonus  = 0.12
	channelWeight  = 0.6
	subjectWeight  = 0.55
	wordsTaste     = 1.1
	viewsWeight    = 0.12
	freshShorts    = 0.12
	unwelcome      = -0.35
	knownAffinity  = 0.12
	enoughLearning = 5
)

type ranked struct {
	ShortCandidate
	score, affinity float64
	followed        bool
}

// PickShorts chooses the next limit Shorts: mostly what the person likes, one in five from elsewhere, never one already
// seen, and never a channel twice in a row.
func PickShorts(cands []ShortCandidate, t *ShortsTaste, p *Profile, visit ShortsVisit, limit int, now time.Time) []ShortCandidate {
	pool := rankShorts(cands, t, p, visit, now)
	sort.SliceStable(pool, func(i, j int) bool { return pool[i].score > pool[j].score })
	recent := slices.Clone(visit.Recent)
	var out []ShortCandidate
	for len(out) < limit {
		place := len(recent)
		explore := t.Turn >= enoughLearning && place%exploreEvery == exploreEvery-1 && !(visit.First && len(out) == 0)
		i := choose(pool, recent, p, explore)
		if i < 0 {
			break
		}
		out, recent = append(out, pool[i].ShortCandidate), append(recent, pool[i].ShortCandidate)
		pool = slices.Delete(pool, i, i+1)
	}
	return out
}

// EligibleShorts leaves out what the person has seen or blocked, and what the visit was just given.
func EligibleShorts(cands []ShortCandidate, t *ShortsTaste, p *Profile, served []uint32) []ShortCandidate {
	skip := make(map[uint32]bool, len(t.Seen)+len(served))
	for _, k := range t.Seen {
		skip[k] = true
	}
	for _, k := range served {
		skip[k] = true
	}
	kept := make([]ShortCandidate, 0, len(cands))
	for _, c := range cands {
		if skip[c.Key] || p.drops(c.Video) {
			continue
		}
		skip[c.Key] = true
		kept = append(kept, c)
	}
	return kept
}

func rankShorts(cands []ShortCandidate, t *ShortsTaste, p *Profile, visit ShortsVisit, now time.Time) []ranked {
	kept := EligibleShorts(cands, t, p, visit.Served)
	df := map[string]float64{}
	for _, c := range kept {
		for _, w := range c.words {
			df[w]++
		}
	}
	total := float64(len(kept))
	// Each page looks at some of them only, drawn by lot: two visits differ, and what is liked still stands out, which
	// more luck in the score would drown among hundreds of Shorts.
	if len(kept) > lookedAt {
		visit.Rand.Shuffle(len(kept), func(i, j int) { kept[i], kept[j] = kept[j], kept[i] })
		kept = kept[:lookedAt]
	}
	at, scripts := now.UnixMilli(), scriptsOf(t)
	bound := t.bound(at)
	pool := make([]ranked, len(kept))
	for i, c := range kept {
		followed := p.Subscriptions[c.Video.UploaderURL]
		a := wordsTaste*t.wordsLiked(c.words, bound, df, total, at) + channelWeight*t.liked(t.Channels, c.Video.UploaderURL, at)
		if c.Subject != "" {
			a += subjectWeight * t.subjectLiked(c.Subject, bound, at)
		}
		s := a + p.taste(c.Video.UploaderURL) + 0.3*c.Gain + freshShorts*recency(c.Video.Uploaded, now) + viewsWeight*renown(c.Video.ViewCount)
		if followed {
			s += followedBonus
		}
		if foreign(c.Video.Title, scripts) || t.strange(c.Video.Title) {
			s -= foreignMalus
		}
		if Nameless(c.Video.Title) {
			s -= namelessMalus
		}
		// A little luck, so that close calls take turns.
		s -= surprise * math.Log(-math.Log(clampUnit(visit.Rand.Float64())))
		pool[i] = ranked{c, s, a, followed}
	}
	return pool
}

// unknown is a Short about which the person's taste says nothing, neither good nor bad.
func (r ranked) unknown() bool {
	return !r.followed && r.affinity > unwelcome && r.affinity < knownAffinity
}

func clampUnit(x float64) float64 { return min(max(x, 1e-6), 1-1e-6) }

// wordsLiked is how much the words of a title are liked, a rare word counting more than one many Shorts carry.
func (t *ShortsTaste) wordsLiked(ws []string, bound map[string]string, df map[string]float64, n float64, now int64) float64 {
	sum, all := 0.0, 0.0
	for _, w := range ws {
		r := math.Log(1 + n/df[w])
		all += r
		sum += r * t.wordLiked(w, ws, bound, now)
	}
	if all == 0 {
		return 0
	}
	return sum / math.Sqrt(all*max(all, 8))
}

// renown is 0 without views or not told, 1 around ten millions.
func renown(views int64) float64 {
	if views <= 0 {
		return 0
	}
	return min(1, math.Log10(float64(views))/7)
}

// choose is the best Short the rules allow at this place; without one, the rules give way one after the other.
func choose(pool []ranked, recent []ShortCandidate, p *Profile, explore bool) int {
	subs := 0
	for _, c := range last(recent, 10) {
		if p.Subscriptions[c.Video.UploaderURL] {
			subs++
		}
	}
	for _, rule := range []struct {
		strict  int
		unknown bool
	}{{2, explore}, {2, false}, {1, false}, {0, false}} {
		for i, c := range pool {
			full := rule.strict > 0 && c.followed && subs >= subsPerTen
			if !full && (!rule.unknown || c.unknown()) && !near(recent, c.ShortCandidate, rule.strict) {
				return i
			}
		}
	}
	return -1
}

func last[T any](s []T, n int) []T { return s[max(0, len(s)-n):] }

// kind is what keeps Shorts apart. Those the videos of the home suggest all come from the same few interests, and no
// subject says so.
func (c ShortCandidate) kind() string {
	if c.Subject == "" && c.Source == Theme {
		return "home"
	}
	return c.Subject
}

// near tells whether a Short looks too much like those just before it.
func near(recent []ShortCandidate, c ShortCandidate, strict int) bool {
	if strict == 0 {
		return false
	}
	gap := channelGap
	if strict == 1 {
		gap = 2
	}
	for _, r := range last(recent, gap) {
		if c.Video.UploaderURL != "" && r.Video.UploaderURL == c.Video.UploaderURL {
			return true
		}
	}
	for _, r := range last(recent, 40) {
		if c.title != "" && r.title == c.title {
			return true
		}
	}
	kind := c.kind()
	if strict < 2 || kind == "" {
		return false
	}
	same := 0
	for _, r := range last(recent, subjectWindow-1) {
		if r.kind() == kind {
			same++
		}
	}
	return same >= subjectMost
}

// scripts are the writing systems other than Latin that someone's words use.
var otherScripts = []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Arabic, unicode.Devanagari,
	unicode.Cyrillic, unicode.Thai, unicode.Hebrew, unicode.Greek, unicode.Bengali, unicode.Tamil, unicode.Telugu}

func scriptsOf(t *ShortsTaste) map[int]bool {
	known := map[int]bool{}
	for w, v := range t.Words {
		if v.Slow <= 0 {
			continue
		}
		for _, r := range w {
			if s := scriptOf(r); s >= 0 {
				known[s] = true
			}
			break
		}
	}
	return known
}

func scriptOf(r rune) int {
	if r < 0x250 {
		return -1
	}
	for i, table := range otherScripts {
		if unicode.Is(table, r) {
			return i
		}
	}
	return -1
}

// foreign is a title mostly in a writing system the person never liked anything in.
func foreign(title string, known map[int]bool) bool {
	strange, letters := 0, 0
	for _, r := range title {
		if !unicode.IsLetter(r) {
			continue
		}
		letters++
		if s := scriptOf(r); s >= 0 && !known[s] {
			strange++
		}
	}
	return strange*2 > letters
}

// strange is a title in a language the person never liked anything in, once theirs are known.
func (t *ShortsTaste) strange(title string) bool {
	known := 0
	for _, n := range t.Languages {
		known += n
	}
	if known < languagesKnown {
		return false
	}
	language := languageOf(title)
	return language != "" && t.Languages[language] == 0
}
