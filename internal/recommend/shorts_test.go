package recommend

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func shelfOf(subjects []string, each int) []ShortCandidate {
	var out []ShortCandidate
	for _, s := range subjects {
		for i := range each {
			v := Video{URL: fmt.Sprintf("https://www.youtube.com/shorts/%s%07d", (s + "____")[:4], i), Title: fmt.Sprintf("%s number%d #%s", s, i, s),
				UploaderURL: fmt.Sprintf("%s-%d", s, i%12), IsShortFormContent: true}
			out = append(out, NewShortCandidate(v, Exploration, s, 0.5))
		}
	}
	return out
}

var eightSubjects = []string{"wood", "chess", "cats", "cars", "music", "space", "bread", "magic"}

type viewer struct {
	taste  *ShortsTaste
	recent []ShortCandidate
	rnd    *rand.Rand
}

func newViewer(seed uint64) *viewer {
	return &viewer{taste: NewShortsTaste(), rnd: rand.New(rand.NewPCG(seed, 1))}
}

// watch plays n Shorts five at a time, whole when liked says so and a second otherwise, and counts them by subject.
func (v *viewer) watch(cands []ShortCandidate, n int, liked func(subject string) bool) map[string]int {
	got := map[string]int{}
	for i := 0; i < n; {
		page := PickShorts(cands, v.taste, &Profile{}, ShortsVisit{Recent: v.recent, First: len(v.recent) == 0, Rand: v.rnd}, 5, time.Now())
		if len(page) == 0 {
			return got
		}
		for _, c := range page {
			i++
			got[c.Subject]++
			v.recent = append(v.recent, c)
			w := ShortWatch{URL: c.Video.URL, Title: c.Video.Title, ChannelURL: c.Video.UploaderURL, Subject: c.Subject, Duration: 30, Watched: 1, At: time.Now().UnixMilli()}
			if liked(c.Subject) {
				w.Watched = 30
			}
			v.taste.Learn(w)
		}
	}
	return got
}

func TestALikedSubjectComesBackAndARefusedOneLeaves(t *testing.T) {
	cands := shelfOf(eightSubjects, 60)
	wood, rest := func(s string) bool { return s == "wood" }, func(s string) bool { return s != "wood" }
	const people = 40
	liked, turned, refused := 0, 0, 0
	for seed := range uint64(people) {
		v := newViewer(seed)
		v.watch(cands, 20, wood)
		liked += v.watch(cands, 20, wood)["wood"]
		v.watch(cands, 5, rest)
		turned += v.watch(cands, 20, rest)["wood"]
		v = newViewer(seed)
		v.watch(cands, 20, rest)
		refused += v.watch(cands, 20, rest)["wood"]
	}
	if liked < 7*people || 2*turned > liked || refused > 2*people {
		t.Errorf("out of 20: liked %d, then refused %d, refused from the start %d", liked/people, turned/people, refused/people)
	}
}

func TestShortsNeverComeBack(t *testing.T) {
	cands := shelfOf(eightSubjects, 40)
	v := newViewer(9)
	v.watch(cands, 300, func(s string) bool { return s == "chess" })
	seen := map[string]bool{}
	for i, c := range v.recent {
		if seen[c.Video.URL] {
			t.Fatalf("%s came back", c.Video.URL)
		}
		seen[c.Video.URL] = true
		if i > 0 && v.recent[i-1].Video.UploaderURL == c.Video.UploaderURL {
			t.Errorf("the same channel twice in a row at %d", i)
		}
	}
	if len(seen) < 300 {
		t.Errorf("only %d Shorts of 320", len(seen))
	}
}

func TestTwoVisitsDiffer(t *testing.T) {
	cands := shelfOf(eightSubjects, 60)
	pick := func(seed uint64) map[string]bool {
		out := map[string]bool{}
		for _, c := range PickShorts(cands, NewShortsTaste(), &Profile{}, ShortsVisit{First: true, Rand: rand.New(rand.NewPCG(seed, 1))}, 30, time.Now()) {
			out[c.Video.URL] = true
		}
		return out
	}
	common, second := 0, pick(2)
	for u := range pick(1) {
		if second[u] {
			common++
		}
	}
	if common > 9 {
		t.Errorf("%d Shorts of 30 on both visits", common)
	}
}

func TestFollowedChannelsStayFew(t *testing.T) {
	cands := shelfOf(eightSubjects, 60)
	p := &Profile{Subscriptions: map[string]bool{}}
	for i := range 12 {
		p.Subscriptions[fmt.Sprint("wood-", i)], p.Subscriptions[fmt.Sprint("cats-", i)] = true, true
	}
	followed := 0
	for _, c := range PickShorts(cands, NewShortsTaste(), p, ShortsVisit{Rand: rand.New(rand.NewPCG(3, 1))}, 30, time.Now()) {
		if p.Subscriptions[c.Video.UploaderURL] {
			followed++
		}
	}
	if followed == 0 || followed > 6 {
		t.Errorf("%d Shorts of followed channels in 30", followed)
	}
}

func TestWhatAViewingTells(t *testing.T) {
	taste := NewShortsTaste()
	like := func(duration, watched float64) float64 {
		return taste.liking(ShortWatch{Duration: duration, Watched: watched})
	}
	if like(60, 60) <= like(10, 10) {
		t.Error("a minute played whole should say more than ten seconds")
	}
	if like(30, 1) >= 0 || like(30, 60) <= like(30, 30)-1e-9 || like(30, 0) != 0 {
		t.Errorf("skipped %v, played twice %v, never started %v", like(30, 1), like(30, 60), like(30, 0))
	}
	if taste.liking(ShortWatch{Refused: true}) > like(30, 1) {
		t.Error("not interested should weigh more than a skip")
	}
}

func TestAShortNeverStartedIsNotSeen(t *testing.T) {
	taste := NewShortsTaste()
	taste.Learn(ShortWatch{URL: "https://www.youtube.com/shorts/aaaaaaaaaaa", Duration: 30})
	if len(taste.Seen) != 0 || taste.Turn != 0 {
		t.Errorf("a Short that did not load was counted: %+v", taste)
	}
}

func TestTheTasteStaysSmall(t *testing.T) {
	taste := NewShortsTaste()
	for i := range 6000 {
		taste.Learn(ShortWatch{URL: fmt.Sprintf("https://www.youtube.com/shorts/%011d", i), Title: fmt.Sprintf("alpha%d beta%d gamma%d", i, i, i),
			ChannelURL: fmt.Sprint("c", i), Subject: fmt.Sprint("s", i), Duration: 30, Watched: 30})
	}
	if len(taste.Words) > 500 || len(taste.Pairs) > 250 || len(taste.Channels) > 750 || len(taste.Subjects) > 250 || len(taste.Seen) > keptSeen {
		t.Errorf("words %d, channels %d, subjects %d, seen %d", len(taste.Words), len(taste.Channels), len(taste.Subjects), len(taste.Seen))
	}
}

func TestTheHomeDoesNotFillAPage(t *testing.T) {
	cands := shelfOf(eightSubjects, 20)
	for i := range 40 {
		cands = append(cands, NewShortCandidate(Video{URL: fmt.Sprintf("https://www.youtube.com/shorts/h%010d", i), Title: fmt.Sprintf("bread%d baking", i),
			UploaderURL: fmt.Sprint("home", i)}, Theme, "", 1))
	}
	taste := NewShortsTaste()
	for range 10 {
		taste.Hint("bread baking", "", time.Now().UnixMilli())
	}
	home := 0
	for _, c := range PickShorts(cands, taste, &Profile{}, ShortsVisit{First: true, Rand: rand.New(rand.NewPCG(3, 1))}, 10, time.Now()) {
		if c.Source == Theme {
			home++
		}
	}
	if home == 0 || home > subjectMost {
		t.Errorf("%d Shorts out of 10 come from the home", home)
	}
}

func TestALanguageNeverWatchedStaysBehind(t *testing.T) {
	for title, want := range map[string]string{"How to cook the best rice": "en", "ISSO FOI IMPRESSIONANTE #shorts": "pt",
		"C'est la vie dans les montagnes": "fr", "AURA FARMING": "", "#aura #farming": "", "": "", "Cómo hacer pan en casa": "es"} {
		if got := languageOf(title); got != want {
			t.Errorf("%q is %q, not %q", title, got, want)
		}
	}
	taste := NewShortsTaste()
	watch := func(title string, seconds float64) {
		taste.Learn(ShortWatch{URL: "https://www.youtube.com/shorts/" + title, Title: title, Duration: 20, Watched: seconds})
	}
	spanish := "Esto es lo mejor de la casa"
	for i := range languagesKnown {
		if taste.strange(spanish) {
			t.Errorf("nothing is known after %d", i)
		}
		watch(fmt.Sprintf("This is how you do the thing %d", i), 20)
	}
	watch(spanish, 1)
	if !taste.strange(spanish) || taste.strange("What is this") || taste.strange("AURA FARMING") {
		t.Error("only a language skipped or never met is strange")
	}
	watch(spanish, 20)
	if taste.strange(spanish) {
		t.Error("a Spanish title was liked")
	}
}

func TestHashtagsAloneAreNoTitle(t *testing.T) {
	for title, want := range map[string]bool{"#aura #farming": true, "": true, "😂 #meme": true, "😂 lol #meme": false, "手作り #wood": false} {
		if Nameless(title) != want {
			t.Errorf("%q: %v", title, !want)
		}
	}
}

func TestViewsNeverOutweighTaste(t *testing.T) {
	quiet, famous := shelfOf(eightSubjects, 40), shelfOf(eightSubjects, 40)
	for i := range famous {
		if famous[i].Subject != "wood" {
			famous[i].Video.ViewCount = 1_000_000_000_000
		}
	}
	for seed := range uint64(20) {
		v := newViewer(seed)
		v.watch(quiet, 20, func(s string) bool { return s == "wood" })
		wood, rest := math.Inf(1), math.Inf(-1)
		for _, r := range rankShorts(famous, v.taste, &Profile{}, ShortsVisit{Rand: v.rnd}, time.Now()) {
			if r.Subject == "wood" {
				wood = min(wood, r.score)
			} else {
				rest = max(rest, r.score)
			}
		}
		if wood <= rest {
			t.Errorf("seed %d: a famous Short scores %.2f, a liked one %.2f", seed, rest, wood)
		}
	}
}

func TestALikedSubjectMayFollowItself(t *testing.T) {
	cands := shelfOf(eightSubjects, 60)
	const people = 40
	together, most := 0, 0
	for seed := range uint64(people) {
		v := newViewer(seed)
		v.watch(cands, 30, func(s string) bool { return s == "wood" })
		for i := range v.recent {
			if i > 0 && v.recent[i].Subject == "wood" && v.recent[i-1].Subject == "wood" {
				together++
			}
			wood := 0
			for _, c := range last(v.recent[:i+1], subjectWindow) {
				if c.Subject == "wood" {
					wood++
				}
			}
			most = max(most, wood)
		}
		for i, c := range v.recent {
			for _, before := range last(v.recent[:i], 2) {
				if before.Video.UploaderURL == c.Video.UploaderURL {
					t.Fatalf("a channel came back at once: %s", c.Video.UploaderURL)
				}
			}
		}
	}
	if together < people || most > subjectMost {
		t.Errorf("wood after wood %d times for %d people, up to %d in ten", together, people, most)
	}
}

func TestARefusalTakesBackWhatWasLiked(t *testing.T) {
	now := time.Now().UnixMilli()
	taste := func(refused bool, watched float64) float64 {
		s := NewShortsTaste()
		w := ShortWatch{URL: "https://www.youtube.com/shorts/aaaaaaaaaaa", Subject: "wood", Duration: 30, Watched: 30, At: now}
		for range 20 {
			s.Learn(w)
		}
		w.Watched, w.Refused = watched, refused
		s.Learn(w)
		return s.slow(s.Subjects["wood"], now)
	}
	if kept, skipped, refused := taste(false, 30), taste(false, 1), taste(true, 0); skipped >= kept || refused > 0 {
		t.Errorf("wood weighs %.2f, %.2f once skipped, %.2f once refused", kept, skipped, refused)
	}
}
