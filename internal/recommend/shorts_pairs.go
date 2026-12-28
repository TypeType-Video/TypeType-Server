package recommend

import (
	"math"
	"slices"
	"strings"
)

const (
	// together is the share of a word's liking that must come from titles where the same word stands next to it.
	together = 0.6
	// twiceLiked is more than one viewing can give: a single title binds nothing.
	twiceLiked = 1.05
	// apart is what is left of a bound word in a title without the other one: "aura farming" says little of farming.
	apart = 0.3
)

func pairsOf(ws []string) []string {
	var out []string
	for i := 1; i < len(ws); i++ {
		out = append(out, ws[i-1]+" "+ws[i])
	}
	return out
}

func (t *ShortsTaste) heft(w weight, now int64) float64 { return 0.9*t.fast(w) + 0.25*t.slow(w, now) }

// bound gives, for each liked word mostly met next to the same other one, the pair they make.
func (t *ShortsTaste) bound(now int64) map[string]string {
	out, best := map[string]string{}, map[string]float64{}
	for pair, w := range t.Pairs {
		v, slow := t.heft(w, now), t.slow(w, now)
		if v <= 0 || slow < twiceLiked {
			continue
		}
		for _, word := range strings.Fields(pair) {
			if v >= together*t.heft(t.Words[word], now) && (v > best[word] || v == best[word] && pair < out[word]) {
				out[word], best[word] = pair, v
			}
		}
	}
	return out
}

// lacks tells that a word is only liked next to another one, which these words do not say.
func lacks(word string, said []string, bound map[string]string) bool {
	for _, other := range strings.Fields(bound[word]) {
		if other != word && !slices.Contains(said, other) {
			return true
		}
	}
	return false
}

// wordLiked is how much a word is liked in a title that says these words.
func (t *ShortsTaste) wordLiked(word string, said []string, bound map[string]string, now int64) float64 {
	v := t.liked(t.Words, word, now)
	if v > 0 && lacks(word, said, bound) {
		return apart * v
	}
	return v
}

// subjectLiked counts the words too: a shelf searched for a liked word holds Shorts whose titles rarely say it.
func (t *ShortsTaste) subjectLiked(name string, bound map[string]string, now int64) float64 {
	said := strings.Fields(name)
	sum := 0.0
	for _, w := range said {
		if v := t.liked(t.Words, w, now); v < 0 || !lacks(w, said, bound) {
			sum += v
		}
	}
	return max(-1, min(t.liked(t.Subjects, name, now)+sum/math.Max(1, float64(len(said))), 1))
}
