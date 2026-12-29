package api

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
)

// guideAgainst is the guide of one person, whose recommender answers with this.
func guideAgainst(t *testing.T, settings recommender.Settings, answer func(recommender.ShortsRequest) string) *shortsGuide {
	s := testCacheServer(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "null") {
			t.Errorf("the service refuses null: %.200s", raw)
		}
		var req recommender.ShortsRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Error(err)
		}
		io.WriteString(w, answer(req))
	}))
	t.Cleanup(srv.Close)
	cfg := recommender.Config{ServiceURL: srv.URL, ShortsTimeout: time.Second}
	s.rec = &recRelay{cfg: cfg, shorts: recommender.NewShorts(recommender.NewClient(cfg, http.DefaultClient), &recommender.Metrics{}, s.Log)}
	s.shelves = newShortsShelves(s)
	return &shortsGuide{s, "guide" + contentPlaybackNonce(), settings.Normalized()}
}

func shortsOf(subject string, n int) []recommend.ShortCandidate {
	out := make([]recommend.ShortCandidate, n)
	for i := range out {
		id := fmt.Sprintf("%.6s%05d", subject+"______", i)
		out[i] = recommend.NewShortCandidate(recommend.Video{URL: "https://www.youtube.com/shorts/" + id, Title: subject + " " + id,
			UploaderURL: "https://www.youtube.com/channel/" + id}, recommend.Exploration, subject, 1)
	}
	return out
}

func tasteOf(shorts []recommend.ShortCandidate) *recommend.ShortsTaste {
	t := recommend.NewShortsTaste()
	var watches []recommend.ShortWatch
	for _, c := range shorts {
		w := recommend.ShortWatch{URL: c.Video.URL, Title: c.Video.Title, ChannelURL: c.Video.UploaderURL, Subject: c.Subject,
			Duration: 20, Watched: 20, At: time.Now().UnixMilli()}
		t.Learn(w)
		watches = append(watches, w)
	}
	t.Keep(watches)
	return t
}

func choose(t *testing.T, g *shortsGuide, cands []recommend.ShortCandidate, wanted []string, taste *recommend.ShortsTaste) ([]recommend.ShortCandidate, bool) {
	visit := recommend.ShortsVisit{Rand: rand.New(rand.NewPCG(1, 2))}
	return g.choose(httptest.NewRequest("POST", "/", nil), cands, wanted, taste, &recommend.Profile{}, nil, visit, 6, time.Now())
}

func TestTheRecommenderChoosesOnlyAmongWhatItWasOffered(t *testing.T) {
	seen := shortsOf("seen", 3)
	g := guideAgainst(t, recommender.Settings{}, func(req recommender.ShortsRequest) string {
		a, b := req.Candidates[4].URL, req.Candidates[2].URL
		return fmt.Sprintf(`{"videos":[{"url":%q},{"url":"https://www.youtube.com/shorts/elsewhere00"},{"url":%q},{"url":%q},{"url":%q}],
"subjects":["Wood","https://evil.example/",""],"channels":["https://www.youtube.com/channel/UCa","https://evil.example/"]}`, a, a, b, seen[0].Video.URL)
	})
	got, ok := choose(t, g, append(shortsOf("wood", 20), seen...), nil, tasteOf(seen))
	if !ok || len(got) != 2 || got[0].Key == got[1].Key || got[0].Subject != "wood" {
		t.Fatalf("got %v %+v", ok, got)
	}
	if w := g.wanted(t.Context()); len(w) != 2 || w[0] != "wood" || w[1] != "https://www.youtube.com/channel/UCa" {
		t.Errorf("asked for next time: %v", w)
	}
}

func TestAnAnswerOfNothingLeavesThePageToTheServer(t *testing.T) {
	for _, answer := range []string{`{}`, `{"videos":null}`, `{"videos":[{"url":"x"}]}`, `[]`, `no`} {
		g := guideAgainst(t, recommender.Settings{}, func(recommender.ShortsRequest) string { return answer })
		if got, ok := choose(t, g, shortsOf("wood", 5), nil, recommend.NewShortsTaste()); ok || len(got) != 0 {
			t.Errorf("%s chose %d Shorts", answer, len(got))
		}
	}
}

func TestATasteLearntWithoutTheRecommenderIsNotLostToIt(t *testing.T) {
	var sent recommender.ShortsRequest
	answer := func(req recommender.ShortsRequest) string { sent = req; return "{}" }
	taste := tasteOf(append(shortsOf("wood", 30), shortsOf("farming", 5)...))
	taste.Last = taste.Last[30:]
	choose(t, guideAgainst(t, recommender.Settings{CustomInterests: []string{"joinery"}}, answer), shortsOf("cats", 5), nil, taste)
	if len(sent.Watches) != 5 || len(sent.Interests) != 2 || sent.Interests[1] != "wood" {
		t.Errorf("sent %d viewings and the interests %v", len(sent.Watches), sent.Interests)
	}
	if len(sent.Channels) != 30 || slices.ContainsFunc(sent.Channels, func(c string) bool { return !strings.Contains(c, "wood") }) {
		t.Errorf("sent the channels %v", sent.Channels)
	}
	only := tasteOf(shortsOf("wood", 5))
	only.Last = only.Last[4:]
	choose(t, guideAgainst(t, recommender.Settings{}.Normalized(), answer), shortsOf("cats", 5), nil, only)
	if sent.Interests == nil || len(sent.Interests) != 0 {
		t.Errorf("nothing to add must be an empty list, not %#v", sent.Interests)
	}
	choose(t, guideAgainst(t, recommender.Settings{ExcludedItems: []string{"video:x"}}, answer), shortsOf("cats", 5), nil, taste)
	if len(sent.Interests)+len(sent.Channels) != 0 {
		t.Errorf("someone who left viewings out sent %v and %v", sent.Interests, sent.Channels)
	}
	choose(t, guideAgainst(t, recommender.Settings{}, answer), shortsOf("cats", 5), nil, tasteOf(shortsOf("wood", 30)))
	if len(sent.Interests) != 0 {
		t.Errorf("the viewings were enough, and yet %v", sent.Interests)
	}
}

func TestWhatThePersonKeepsBackIsNotSent(t *testing.T) {
	watched := shortsOf("wood", 4)
	watched[3].Video.UploaderURL = "https://www.youtube.com/channel/UCquiet"
	taste := tasteOf(watched)
	taste.Last[1].At = time.Now().Add(-40 * 24 * time.Hour).UnixMilli()
	id := strings.TrimPrefix(watched[0].Video.URL, "https://www.youtube.com/shorts/")
	settings := recommender.Settings{ExcludedItems: []string{"video:https://www.youtube.com/watch?v=" + id}, IgnoredSignals: []string{"channel:UCquiet"},
		RetentionDays: map[string]int{shortsHistory: 30}, CustomInterests: []string{"joinery"}}
	var sent recommender.ShortsRequest
	g := guideAgainst(t, settings, func(req recommender.ShortsRequest) string { sent = req; return "{}" })
	choose(t, g, shortsOf("cats", 5), nil, taste)
	if len(sent.Watches) != 1 || sent.Watches[0].Title != watched[2].Video.Title {
		t.Errorf("sent %+v", sent.Watches)
	}
	if len(sent.Interests) != 1 || len(sent.Candidates) != 5 {
		t.Errorf("sent %d interests and %d candidates", len(sent.Interests), len(sent.Candidates))
	}
}

func TestWhatIsOfferedHoldsSomeOfEverySubject(t *testing.T) {
	cands := shortsOf("wood", 400)
	for i := range 40 {
		cands = append(cands, shortsOf(fmt.Sprintf("s%02d", i), 20)...)
	}
	count := map[string]int{}
	got := offeredShorts(cands, []string{"wood"}, false, rand.New(rand.NewPCG(3, 4)))
	for _, c := range got {
		count[c.Subject]++
	}
	if len(got) != shortsOffered || count["wood"] < wantedOffered || len(count) != 41 {
		t.Errorf("%d offered, %d of what was asked, %d subjects", len(got), count["wood"], len(count))
	}
}

func TestTheSubjectsAnyoneGetsComeLastForSomeoneKnown(t *testing.T) {
	cands := append(shortsOf("wood", 400), shortsOf("cats", 400)...)
	for _, c := range shortsOf("found", 90) {
		c.Subject = ""
		cands = append(cands, c)
	}
	count := map[string]int{}
	got := offeredShorts(cands, []string{"wood"}, true, rand.New(rand.NewPCG(3, 4)))
	for _, c := range got {
		count[c.Subject]++
	}
	if len(got) != shortsOffered || count["wood"] < wantedOffered || count[""] != 90 {
		t.Errorf("%d offered, %d of what was asked, %d found, %d of the rest", len(got), count["wood"], count[""], count["cats"])
	}
}

func TestTheLastViewingsStayFewAndShort(t *testing.T) {
	taste := recommend.NewShortsTaste()
	for i := range 40 {
		var some []recommend.ShortWatch
		for k := range 10 {
			some = append(some, recommend.ShortWatch{URL: fmt.Sprintf("https://www.youtube.com/shorts/%011d", i*10+k), Title: strings.Repeat("é", 400),
				ChannelURL: "https://www.youtube.com/channel/UCaaaaaaaaaaaaaaaaaaaaaa", Duration: 20, Watched: float64(i*10 + k)})
		}
		taste.Keep(some)
	}
	if len(taste.Last) != 300 || taste.Last[299].Watched != 399 || len([]rune(taste.Last[0].Title)) != 120 {
		t.Errorf("%d kept, the last played %v s", len(taste.Last), taste.Last[299].Watched)
	}
	raw, err := pack(taste)
	if err != nil || len(raw) > 40_000 {
		t.Errorf("takes %d bytes, %v", len(raw), err)
	}
}
