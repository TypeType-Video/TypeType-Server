package recommend

import "strings"

// IsShort trusts what YouTube says: a video of one minute may as well be an ordinary wide one.
func IsShort(v Video) bool {
	return v.IsShortFormContent || strings.Contains(v.URL, "/shorts/")
}

func jaccard(a, b []string) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	in := set(a)
	inter, union := 0, len(in)
	for x := range set(b) {
		if in[x] {
			inter++
		} else {
			union++
		}
	}
	return float64(inter) / float64(union)
}

// DedupeShorts drops repeated or near-identical titles, and more than two Shorts from one followed channel.
func DedupeShorts(cands []Tagged, followed map[string]bool) []Tagged {
	seenKeys := map[string]bool{}
	var seenTokens [][]string
	perChannel := map[string]int{}
	var out []Tagged
	for _, t := range cands {
		v := t.Video
		key, tokens := semanticKey(v.Title), Tokenize(v.Title)
		if key != "" && seenKeys[key] {
			continue
		}
		near := false
		for _, prev := range seenTokens {
			if jaccard(prev, tokens) >= 0.60 {
				near = true
				break
			}
		}
		if len(tokens) > 0 && near || followed[v.UploaderURL] && perChannel[v.UploaderURL] >= 2 {
			continue
		}
		if key != "" {
			seenKeys[key] = true
		}
		if len(tokens) > 0 {
			seenTokens = append(seenTokens, tokens)
		}
		perChannel[v.UploaderURL]++
		out = append(out, t)
	}
	return out
}
