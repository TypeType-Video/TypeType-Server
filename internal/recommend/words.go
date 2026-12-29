package recommend

import (
	"strings"
	"unicode"
)

// unspaced are the writing systems that do not put spaces between words: their titles compare by pairs of characters.
var unspaced = []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai}

// words are the distinct words of a title that can tell its subject, in any writing system.
func words(title string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(w string) {
		if w != "" && !topicStopWords[w] && !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	for _, f := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	}) {
		runes := []rune(f)
		if unicode.In(runes[0], unspaced...) {
			for i := 0; i+1 < len(runes); i++ {
				add(string(runes[i : i+2]))
			}
			continue
		}
		if t := normalizeToken(f); len(t) >= 3 {
			add(t)
		} else if t == "" && len(runes) >= 3 {
			add(f)
		}
	}
	return out
}
