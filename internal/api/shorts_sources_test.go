package api

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

// thisWeek answers the searches for Shorts of the last seven days, and leaves the rest to the hashtags.
type thisWeek struct {
	*fakeShorts
	ids      []string
	searches int
}

func (f *thisWeek) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(r.URL.Path, "/search") {
		return f.fakeShorts.RoundTrip(r)
	}
	f.searches++
	if f.ids == nil {
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	}
	var cards []string
	for _, id := range f.ids {
		cards = append(cards, `{"shortsLockupViewModel":{"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"`+id+`"}}},"overlayMetadata":{"primaryText":{"content":"New"}},
"accessibilityText":"New, 9 thousand views, 3 hours ago - play Short"}}`)
	}
	answer := `{"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[
{"gridShelfViewModel":{"contents":[` + strings.Join(cards, ",") + `]}}]}}]}}}}}`
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
}

func TestAShelfMixesTheShortsOfTheWeekWithThoseOfItsHashtag(t *testing.T) {
	f := &thisWeek{fakeShorts: &fakeShorts{}, ids: []string{"aaaaaaaaaaa", "bbbbbbbbbbb"}}
	b := shelvesAgainst(t, f.fakeShorts)
	b.s.YT = youtube.NewClientWithHTTP(&http.Client{Transport: f})
	name := "chess" + contentPlaybackNonce()
	<-b.fill(name, false)
	l := b.at(t.Context(), name)
	if len(l.shorts) != 38 || !strings.HasSuffix(l.shorts[0].Video.URL, "aaaaaaaaaaa") || !strings.HasSuffix(l.shorts[2].Video.URL, "bbbbbbbbbbb") {
		t.Fatalf("shelf of %d", len(l.shorts))
	}
	if l.shorts[0].Video.UploaderURL == "" || !l.deeper {
		t.Errorf("channel %q, deeper %v", l.shorts[0].Video.UploaderURL, l.deeper)
	}
}

func TestAShelfDoesWithoutTheWeekWhenTheSearchRefuses(t *testing.T) {
	f := &thisWeek{fakeShorts: &fakeShorts{}}
	b := shelvesAgainst(t, f.fakeShorts)
	b.s.YT = youtube.NewClientWithHTTP(&http.Client{Transport: f})
	one, two := "chess"+contentPlaybackNonce(), "cats"+contentPlaybackNonce()
	<-b.fill(one, false)
	<-b.fill(two, false)
	if l := b.at(t.Context(), two); len(l.shorts) != 36 {
		t.Errorf("%d Shorts", len(l.shorts))
	}
	if f.searches != 1 {
		t.Errorf("%d searches after a refusal", f.searches)
	}
}

func TestTheHashtagWaitsWhileTheWeekIsEnough(t *testing.T) {
	f := &thisWeek{fakeShorts: &fakeShorts{}}
	for i := range enoughThisWeek {
		f.ids = append(f.ids, fmt.Sprintf("week%07d", i))
	}
	b := shelvesAgainst(t, f.fakeShorts)
	b.s.YT = youtube.NewClientWithHTTP(&http.Client{Transport: f})
	name := "chess" + contentPlaybackNonce()
	<-b.fill(name, false)
	if l := b.at(t.Context(), name); len(l.shorts) != enoughThisWeek || !l.deeper {
		t.Fatalf("shelf of %d, deeper %v", len(l.shorts), l.deeper)
	}
	<-b.fill(name, true)
	if l := b.at(t.Context(), name); len(l.shorts) != enoughThisWeek+36 || !l.deeper {
		t.Errorf("shelf of %d, deeper %v", len(l.shorts), l.deeper)
	}
}

func TestAnOldShortNobodyWatchedIsLeftOut(t *testing.T) {
	now := time.Now()
	short := func(id string, days int, views int64) youtube.VideoItem {
		return youtube.VideoItem{URL: id, ViewCount: views, Uploaded: now.Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()}
	}
	undated := youtube.VideoItem{URL: "undated", ViewCount: 900, Uploaded: -1}
	items := []youtube.VideoItem{short("new", 0, 300), short("yesterday", 1, 400), short("old", 400, 90_000), undated, short("untold", 90, -1)}
	for i := range enoughThisWeek - 3 {
		items = append(items, short(fmt.Sprintf("liked%d", i), 30, 1_000_000))
	}
	left := map[string]bool{}
	for _, v := range watched(items, now) {
		left[v.URL] = true
	}
	if len(left) != enoughThisWeek || !left["new"] || !left["untold"] || !left["old"] || left["yesterday"] || left["undated"] {
		t.Errorf("kept %v", left)
	}
}

func TestAShortNamedByHashtagsAloneIsNotOffered(t *testing.T) {
	kept := readShelf([]youtube.VideoItem{{URL: "https://www.youtube.com/shorts/aaaaaaaaaaa", Title: "#funny #gaming"},
		{URL: "https://www.youtube.com/shorts/bbbbbbbbbbb", Title: "Best spawn trap #gaming"}}, recommend.Exploration, "gaming", subjectGain)
	if len(kept) != 1 || kept[0].Video.Title != "Best spawn trap #gaming" {
		t.Fatalf("%d kept", len(kept))
	}
}

// aChannel publishes one Short, and YouTube plays another channel's after it.
type aChannel struct{ *fakeShorts }

func (f aChannel) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := func(s string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(s)), Request: r}, nil
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/feeds/"):
		return answer(`<feed><title>C</title><entry><videoId>newestshort</videoId><title>New bench</title><published>2026-12-28T10:00:00+00:00</published></entry></feed>`)
	case strings.HasSuffix(r.URL.Path, "/reel/reel_watch_sequence"):
		return answer(`{"entries":[{"command":{"reelWatchEndpoint":{"videoId":"newestshort"}}},{"command":{"reelWatchEndpoint":{"videoId":"aaaaaaaaaaa"}}}]}`)
	}
	return f.fakeShorts.RoundTrip(r)
}

func TestWhatFollowsALikedChannelIsOfferedToo(t *testing.T) {
	f := &fakeShorts{}
	b := shelvesAgainst(t, f)
	b.s.YT = youtube.NewClientWithHTTP(&http.Client{Transport: aChannel{f}})
	channel := "https://www.youtube.com/channel/UC" + contentPlaybackNonce()
	if _, ok := b.load(t.Context(), nextTo(channel), storedShelf{}, false); ok {
		t.Error("nothing is known of the channel yet")
	}
	<-b.fill(channel, false)
	b.resting[fromCards] = time.Now().Add(time.Minute)
	if _, ok := b.load(t.Context(), nextTo(channel), storedShelf{}, false); ok || b.asked[ofNext] > 0 {
		t.Error("nothing is asked while YouTube refuses the cards")
	}
	b.resting[fromCards] = time.Time{}
	b.gather(t.Context(), []string{channel}, nil)
	<-b.fill(nextTo(channel), false)
	l := b.at(t.Context(), nextTo(channel))
	if len(l.shorts) != 1 || !strings.HasSuffix(l.shorts[0].Video.URL, "aaaaaaaaaaa") || l.shorts[0].Source != recommend.Neighbour || l.shorts[0].Subject != "" {
		t.Fatalf("%+v", l.shorts)
	}
}

func TestShelvesWaitWhileYouTubeRefusesTheCards(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusForbidden} {
		f := &fakeShorts{}
		b := shelvesAgainst(t, f)
		b.s.YT = youtube.NewClientWithHTTP(&http.Client{Transport: withoutCards{f, status}})
		name := "chess" + contentPlaybackNonce()
		b.resting[fromSearch] = time.Now().Add(time.Hour)
		if after, ok := b.load(t.Context(), name, storedShelf{}, false); ok {
			t.Errorf("status %d: an empty shelf of %d is kept", status, len(after.Items))
		}
		asked := f.asked.Load()
		if _, ok := b.load(t.Context(), name, storedShelf{}, false); ok || f.asked.Load() != asked {
			t.Errorf("status %d: YouTube is asked again at once", status)
		}
	}
}

type withoutCards struct {
	*fakeShorts
	status int
}

func (f withoutCards) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/watch_videos" {
		return &http.Response{StatusCode: f.status, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
	}
	return f.fakeShorts.RoundTrip(r)
}
