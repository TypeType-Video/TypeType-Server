package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

// watchPages answers each related request with one video named after the asked one, or refuses them all.
type watchPages struct {
	asked  atomic.Int32
	refuse atomic.Bool
}

func (w *watchPages) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.Contains(r.URL.Path, "/next") {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	}
	w.asked.Add(1)
	if w.refuse.Load() {
		return &http.Response{StatusCode: 403, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
	}
	var body struct{ VideoID string }
	json.NewDecoder(r.Body).Decode(&body)
	answer := fmt.Sprintf(`{"contents":{"twoColumnWatchNextResults":{"secondaryResults":{"secondaryResults":{"results":[
{"compactVideoRenderer":{"videoId":"%s","title":{"simpleText":"beside"}}}]}}}}}`, "n"+body.VideoID[1:])
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
}

func seedsNamed(run string, n int) []recommend.Seed {
	var out []recommend.Seed
	for i := range n {
		out = append(out, recommend.Seed{URL: youtube.WatchURL(fmt.Sprintf("s%s%03d", run, i)), Weight: 1})
	}
	return out
}

func TestNeighboursComeFromWhatWasAlreadyAnswered(t *testing.T) {
	s, web := testCacheServer(t), &watchPages{}
	s.YT = youtube.NewClientWithHTTP(&http.Client{Transport: web})
	seeds := seedsNamed(fmt.Sprintf("%07d", time.Now().UnixNano()%10_000_000), 9)
	id := func(i int) string { return strings.TrimPrefix(seeds[i].URL, youtube.WatchURL("")) }
	t.Cleanup(func() {
		for i := range seeds {
			s.Cache.Delete(t.Context(), neighboursKey+id(i))
		}
	})
	for i := range 3 {
		s.keepNeighbours(t.Context(), id(i), youtube.Suggested{Videos: []youtube.VideoItem{{URL: "kept"}}, Shorts: []youtube.VideoItem{{URL: "short"}}})
	}
	videos, shorts := s.neighboursOf(t.Context(), seeds, 4)
	if web.asked.Load() != 4 || len(videos) != 7 || len(shorts) != 7 {
		t.Fatalf("asked %d times for %d lists", web.asked.Load(), len(videos))
	}
	if videos[0].Videos[0].URL != "kept" || shorts[0].Videos[0].URL != "short" || videos[3].Seed.URL != seeds[3].URL {
		t.Fatalf("lists out of order: %+v", videos)
	}
	if again, _ := s.neighboursOf(t.Context(), seeds[:7], 4); web.asked.Load() != 4 || len(again) != 7 {
		t.Fatalf("an answer already received was asked again: %d", web.asked.Load())
	}
	web.refuse.Store(true)
	s.neighboursOf(t.Context(), seeds[7:8], 4)
	refusals := web.asked.Load()
	web.refuse.Store(false)
	if after, _ := s.neighboursOf(t.Context(), seeds[7:], 4); len(after) != 0 || web.asked.Load() != refusals {
		t.Fatal("a refusal must stop the requests of every home page for a while")
	}
}

func TestSubjectsTakeTurns(t *testing.T) {
	list := func(urls ...string) (out []youtube.VideoItem) {
		for _, u := range urls {
			out = append(out, youtube.VideoItem{URL: u})
		}
		return out
	}
	var got []string
	for _, v := range inTurn([][]youtube.VideoItem{list("a1", "a2", "a3"), nil, list("b1", "a2")}) {
		got = append(got, v.URL)
	}
	if !slices.Equal(got, []string{"a1", "b1", "a2", "a3"}) {
		t.Fatalf("%v", got)
	}
}
