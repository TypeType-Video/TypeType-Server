package recommend

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func watchedOn(n int, channels int) []Watched {
	var out []Watched
	for i := range n {
		out = append(out, Watched{URL: fmt.Sprintf("h%d", i), Title: fmt.Sprintf("title %d", i), ChannelURL: fmt.Sprintf("c%d", i%channels),
			Duration: 600, Position: 500})
	}
	return out
}

func TestSeedsStartFromWhatIsWatched(t *testing.T) {
	history := watchedOn(200, 100)
	history[1].Position = 5
	feed := []Video{{URL: "feed", UploaderURL: "followed"}}
	first := Seeds(history, []string{"f0", "f1", "f2", "f3"}, feed, 10, 1)
	seen := map[string]bool{}
	for _, s := range first {
		if seen[s.URL] {
			t.Errorf("%s twice", s.URL)
		}
		seen[s.URL] = true
	}
	if len(first) != 10 || first[0].URL != "h0" || !seen["h2"] || seen["h1"] || seen["feed"] {
		t.Errorf("a video closed at once must not count, and subscriptions only fill up: %+v", first)
	}
	liked := 0
	for _, s := range first {
		if strings.HasPrefix(s.URL, "f") {
			liked++
		}
	}
	if liked != 2 {
		t.Errorf("%d favorites", liked)
	}
	same := 0
	for _, s := range Seeds(history, nil, feed, 10, 2) {
		if seen[s.URL] {
			same++
		}
	}
	if same > 7 {
		t.Errorf("the older starting points did not move: %d the same", same)
	}
}

func TestSeedsWithoutHistory(t *testing.T) {
	feed := []Video{{URL: "short", IsShortFormContent: true}, {URL: "live", IsLive: true}, {URL: "a", UploaderURL: "x"}, {URL: "b", UploaderURL: "x"}, {URL: "c", UploaderURL: "y"}}
	got := ""
	for _, s := range Seeds(nil, nil, feed, 10, 0) {
		got += s.URL
	}
	if got != "ac" {
		t.Errorf("got %q", got)
	}
	if len(Seeds(nil, nil, nil, 10, 0)) != 0 {
		t.Error("a new account has nothing to start from")
	}
}

func TestWordsOfEveryWriting(t *testing.T) {
	for title, want := range map[string]string{
		"The 10 Best Pizzas à Paris!": "best|pizzas|paris",
		"日本料理":                        "日本|本料|料理",
		"Астрономия и космос":         "астрономия|космос",
		"!!!":                         "",
	} {
		if got := strings.Join(words(title), "|"); got != want {
			t.Errorf("%s: %q", title, got)
		}
	}
}

func TestDiscoverPutsWhatLooksLikeTheHistoryFirst(t *testing.T) {
	history := []Watched{{Title: "Sourdough bread at home", ChannelURL: "baker"}, {Title: "Bread crust explained", ChannelURL: "baker"}}
	p := &Profile{Subscriptions: map[string]bool{"followed": true}, Seen: map[string]bool{"seen": true}}
	near := []Neighbours{beside(1,
		Video{URL: "1", Title: "Celebrity gossip of the week"},
		Video{URL: "2", Title: "The bread every baker makes"},
		Video{URL: "3", Title: "Something else", UploaderURL: "baker"},
		Video{URL: "seen", Title: "Bread again"},
		Video{URL: "4", Title: "Bread from a followed channel", UploaderURL: "followed"},
		Video{URL: "5", Title: "Bread short", IsShortFormContent: true},
	)}
	got := names(Discover(p, history, near, []Video{{URL: "popular"}, {URL: "marathon", Duration: 9 * 3600}}, 10, time.Now()))
	if got != "231popular" && got != "321popular" {
		t.Errorf("order %q", got)
	}
	if got := names(DiscoverShorts(p, history, near, nil, 10, time.Now())); got != "5" {
		t.Errorf("Shorts %q", got)
	}
}

func TestSeedsTakeTurns(t *testing.T) {
	var a, b []Video
	for i := range 20 {
		a = append(a, Video{URL: fmt.Sprintf("a%02d ", i)})
		b = append(b, Video{URL: fmt.Sprintf("b%02d ", i)})
	}
	got := names(Discover(&Profile{}, nil, []Neighbours{beside(1, a...), beside(0.7, b...)}, nil, 20, time.Now()))
	if n := strings.Count(got, "b"); n < 6 {
		t.Errorf("the second seed only gave %d videos: %s", n, got)
	}
}

func TestWatchedChannels(t *testing.T) {
	seen := func(channel string) Watched { return Watched{ChannelURL: channel} }
	history := []Watched{seen("once"), seen("twice"), seen("often"), seen("followed"), seen("often"), seen("twice"), seen("often"), seen("followed"), seen(""), seen("")}
	if got := strings.Join(WatchedChannels(history, map[string]bool{"followed": true}, 5), " "); got != "often twice" {
		t.Errorf("got %q", got)
	}
}

func TestShortsNeverComeBack(t *testing.T) {
	pool := &Pool{SourceByURL: map[string]Source{}}
	for i := range 40 {
		v := Video{URL: fmt.Sprint("sub", i), Title: fmt.Sprint("sub", i), UploaderURL: fmt.Sprint("c", i%9)}
		pool.Subscriptions, pool.SourceByURL[v.URL] = append(pool.Subscriptions, v), Subscription
	}
	for i := range 10 {
		v := Video{URL: fmt.Sprint("new", i), Title: fmt.Sprint("new", i), UploaderURL: fmt.Sprint("d", i)}
		pool.Discovery, pool.SourceByURL[v.URL] = append(pool.Discovery, v), Theme
	}
	seen, c := map[string]bool{}, Cursor{}
	for range 10 {
		page := MixShorts(pool, c, 10, IntentAuto, time.Now())
		for _, v := range page.Items {
			if seen[v.URL] {
				t.Fatalf("%s came back", v.URL)
			}
			seen[v.URL] = true
		}
		if page.NextCursor == "" {
			break
		}
		c, _ = DecodeCursor(page.NextCursor)
	}
	if len(seen) < 25 {
		t.Errorf("only %d Shorts of 50", len(seen))
	}
}

func TestSeedsReachTheWholeHistory(t *testing.T) {
	for _, size := range []int{36, 37, 74, 75} {
		var history []Watched
		for i := range size + 7 {
			history = append(history, Watched{URL: fmt.Sprint("v", i), ChannelURL: fmt.Sprint("c", i)})
		}
		seen := map[string]bool{}
		for turn := range int64(size) {
			for _, s := range Seeds(history, nil, nil, 14, turn) {
				seen[s.URL] = true
			}
		}
		if len(seen) != size+7 {
			t.Errorf("history of %d: only %d videos ever led anywhere", size+7, len(seen))
		}
	}
}
