package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

func played(id, title string, watched float64) shortPlayed {
	return shortPlayed{URL: "https://www.youtube.com/shorts/" + id, Title: title, ChannelURL: "https://www.youtube.com/channel/UC" + id, Duration: 30, Watched: watched}
}

func TestWatchedShortsStayWithinWhatIsPossible(t *testing.T) {
	c := recommend.NewShortCandidate(recommend.Video{URL: "https://www.youtube.com/shorts/aaaaaaaaaaa", Title: "Known"}, recommend.Exploration, "wood", 1)
	about := map[uint32]recommend.ShortCandidate{c.Key: c}
	long := played("bbbbbbbbbbb", strings.Repeat("x", 5000), 1e12)
	long.Duration = 1e9
	got := watchedShorts([]shortPlayed{played("aaaaaaaaaaa", "Told otherwise", 12), long, {URL: "not a video"}}, about, time.Now())
	if len(got) != 2 {
		t.Fatalf("got %d viewings", len(got))
	}
	if got[0].Title != "Known" || got[0].Subject != "wood" || got[0].Watched != 12 {
		t.Errorf("the shelf should say what the Short is: %+v", got[0])
	}
	if len(got[1].Title) > longestTitle || got[1].Duration > longestShort || got[1].Watched > longestShort*mostLoops {
		t.Errorf("not bounded: duration %v, watched %v, title %d", got[1].Duration, got[1].Watched, len(got[1].Title))
	}
}

func TestAShortOfUnknownLengthIsStillSeen(t *testing.T) {
	p := played("aaaaaaaaaaa", "No length", 5)
	p.Duration = -1
	taste := recommend.NewShortsTaste()
	taste.Learn(watchedShorts([]shortPlayed{p}, nil, time.Now())[0])
	if len(taste.Seen) != 1 || taste.Turn != 0 {
		t.Errorf("seen %d, learnt from %d", len(taste.Seen), taste.Turn)
	}
}

func TestShelvesKeepToTheirHourAndRestAlone(t *testing.T) {
	b := newShortsShelves(&Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	now := time.Now()
	b.failed(fromSearch, fmt.Errorf("innertube status 403 on search"))
	if b.allowed(fromSearch, now) || !b.allowed(fromPlayer, now) {
		t.Error("a refused search should rest, and only the search")
	}
	if b.allowed(fromThisWeek, now) {
		t.Error("the search is refused whatever the age asked for")
	}
	n, feeds, searches, nexts := 1, 0, 0, 0
	for b.allowed(fromTags, now) {
		n++
	}
	for b.allowed(fromChannels, now) {
		feeds++
	}
	for b.allowed(fromNext, now) {
		nexts++
	}
	b.resting[fromSearch] = time.Time{}
	for b.allowed(fromThisWeek, now) {
		searches++
	}
	if n != asksPerHour || feeds != feedsPerHour || searches != searchesPerHour || nexts != nextPerHour {
		t.Errorf("%d requests, %d feeds, %d searches and %d sequences in an hour", n, feeds, searches, nexts)
	}
	if later := now.Add(time.Hour); !b.allowed(fromChannels, later) || !b.allowed(fromTags, later) {
		t.Error("the next hour starts anew")
	}
}

// TestShortsTasteIsKept runs against the test database (TEST_DATABASE_URL): what is played is kept, and goes when asked.
func TestShortsTasteIsKept(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := &Server{DB: pool, Cache: testCacheServer(t).Cache}
	const user = "shorts-taste-test"
	defer pool.Exec(ctx, "DELETE FROM shorts_taste WHERE user_id = $1", user)
	for i := range 3 {
		w := watchedShorts([]shortPlayed{played(fmt.Sprintf("aaaaaaaaaa%d", i), "Hand cut joinery", 30)}, nil, time.Now())
		if _, err := s.learnShorts(ctx, user, w, func(*recommend.ShortsTaste) {}, true, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	taste, ok := s.shortsTaste(ctx, user)
	if !ok || len(taste.Seen) != 3 || len(taste.LikedSubjects(5, time.Now().UnixMilli())) == 0 {
		t.Fatalf("not kept: %v %+v", ok, taste)
	}
	if len(taste.Last) != 3 {
		t.Errorf("%d viewings kept for the recommender", len(taste.Last))
	}
	(&shortsGuide{s: s, user: user}).remember(ctx, taste, "memory")
	if err := s.dropShortViewings(ctx, user); err != nil {
		t.Fatal(err)
	}
	if left, _ := s.shortsTaste(ctx, user); len(left.Last) != 0 || left.Memory != nil || len(left.Seen) != 3 {
		t.Errorf("%d viewings left, %d Shorts seen", len(left.Last), len(left.Seen))
	}
	again := watchedShorts([]shortPlayed{played("bbbbbbbbbbb", "Hand cut joinery", 30)}, nil, time.Now())
	s.learnShorts(ctx, user, again, func(*recommend.ShortsTaste) {}, true, time.Now().UnixMilli())
	if alone, err := s.learnShorts(ctx, user, again, func(*recommend.ShortsTaste) {}, false, time.Now().UnixMilli()); err != nil || len(alone.Last) != 0 {
		t.Errorf("viewings stay without a recommender: %v, %v", alone.Last, err)
	}
	rt := NewRouter()
	rt.Handle("DELETE", "/taste", func(w http.ResponseWriter, r *http.Request) { s.forgetShorts(w, r, user) })
	w := httptest.NewRecorder()
	rt.Handler().ServeHTTP(w, httptest.NewRequest("DELETE", "/taste", nil))
	if _, ok := s.shortsTaste(ctx, user); ok || w.Code != http.StatusNoContent {
		t.Errorf("still kept after %d", w.Code)
	}
	if raw, err := json.Marshal(taste); err != nil || len(raw) > 4000 {
		t.Errorf("three Shorts take %d bytes, %v", len(raw), err)
	}
}

// fakeShorts answers for YouTube: 36 Shorts a page under any hashtag, and refusals where told.
type fakeShorts struct {
	refuse string
	asked  atomic.Int64
}

func (f *fakeShorts) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := func(code int, s string) (*http.Response, error) {
		h := http.Header{"Content-Type": {"application/json"}}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(s)), Request: r}, nil
	}
	f.asked.Add(1)
	if f.refuse != "" && strings.Contains(r.URL.Path, f.refuse) {
		return answer(http.StatusForbidden, "{}")
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/browse"):
		var cards []string
		page := f.asked.Load()
		for i := range 36 {
			cards = append(cards, fmt.Sprintf(`{"richItemRenderer":{"content":{"shortsLockupViewModel":{"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"%05d%06d"}}}}}}}`, page, i))
		}
		cards = append(cards, `{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"more"}}}}`)
		return answer(200, `{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[`+strings.Join(cards, ",")+`]}}]}`)
	case r.URL.Path == "/watch_videos":
		res, _ := answer(303, "")
		res.Header.Set("Location", "https://www.youtube.com/watch?list="+r.URL.Query().Get("video_ids"))
		return res, nil
	case strings.HasSuffix(r.URL.Path, "/next"):
		var body struct {
			PlaylistID string `json:"playlistId"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		var cards []string
		for _, id := range strings.Split(body.PlaylistID, ",") {
			cards = append(cards, fmt.Sprintf(`{"playlistPanelVideoRenderer":{"videoId":"%s","title":{"simpleText":"Short %s"},"lengthText":{"simpleText":"0:30"},
"shortBylineText":{"runs":[{"text":"C","navigationEndpoint":{"browseEndpoint":{"browseId":"UC%s00000000000"}}}]}}}`, id, id, id))
		}
		return answer(200, `{"contents":{"twoColumnWatchNextResults":{"playlist":{"playlist":{"contents":[`+strings.Join(cards, ",")+`]}}}}}`)
	}
	return answer(200, "{}")
}

func shelvesAgainst(t *testing.T, f *fakeShorts) *shortsShelves {
	s := testCacheServer(t)
	s.Log, s.YT = slog.New(slog.NewTextHandler(io.Discard, nil)), youtube.NewClientWithHTTP(&http.Client{Transport: f})
	return newShortsShelves(s)
}

func TestAShelfGrowsAndIsAskedOnce(t *testing.T) {
	f := &fakeShorts{}
	b := shelvesAgainst(t, f)
	name := "chess" + contentPlaybackNonce()
	one, two := b.fill(name, false), b.fill(name, false)
	if one != two {
		t.Error("two people waiting for a subject should share one request")
	}
	<-one
	l := b.at(t.Context(), name)
	if len(l.shorts) != 36 || l.stale || !l.deeper || l.shorts[0].Video.UploaderURL == "" || l.shorts[0].Subject != name {
		t.Fatalf("shelf of %d, stale %v, deeper %v", len(l.shorts), l.stale, l.deeper)
	}
	for range 8 {
		<-b.fill(name, true)
	}
	if l = b.at(t.Context(), name); len(l.shorts) != shelfDeepest || l.deeper {
		t.Errorf("shelf of %d, deeper %v", len(l.shorts), l.deeper)
	}
}

func TestARefusalLeavesTheShelfAsItWas(t *testing.T) {
	f := &fakeShorts{}
	b := shelvesAgainst(t, f)
	name := "chess" + contentPlaybackNonce()
	<-b.fill(name, false)
	f.refuse = "/youtubei/"
	<-b.fill(name, true)
	if l := b.at(t.Context(), name); len(l.shorts) != 36 {
		t.Errorf("%d Shorts left after a refusal", len(l.shorts))
	}
	before := f.asked.Load()
	<-b.fill("cats"+name, false)
	<-b.fill("dogs"+name, false)
	if n := f.asked.Load() - before; n > 1 {
		t.Errorf("%d requests while YouTube refuses", n)
	}
}

func TestRecentShortsAreKnownFromThePoolToo(t *testing.T) {
	short := func(id string) recommend.ShortCandidate {
		return recommend.NewShortCandidate(recommend.Video{URL: "https://www.youtube.com/shorts/" + id, UploaderURL: id}, recommend.Theme, "", 1)
	}
	shelf, pool, gone := short("aaaaaaaaaaa"), short("bbbbbbbbbbb"), short("ccccccccccc")
	got := recentShorts([]uint32{pool.Key, gone.Key, shelf.Key}, map[uint32]recommend.ShortCandidate{shelf.Key: shelf}, []recommend.ShortCandidate{pool, short("ddddddddddd")})
	if len(got) != 2 || got[0].Video.UploaderURL != "bbbbbbbbbbb" || got[1].Video.UploaderURL != "aaaaaaaaaaa" {
		t.Errorf("got %+v", got)
	}
}

func TestBareShelvesHoldNoShort(t *testing.T) {
	b := newShortsShelves(&Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	b.keep("wood", storedShelf{})
	if !b.bare() {
		t.Error("a shelf YouTube refused to fill holds nothing")
	}
	b.keep("chess", storedShelf{Items: []youtube.VideoItem{{URL: "https://www.youtube.com/shorts/aaaaaaaaaaa", Title: "Mate in one"}}})
	if b.bare() {
		t.Error("one Short is something to show")
	}
}

func TestAFeedIsNotOverWhileMoreCanBeFound(t *testing.T) {
	b := newShortsShelves(&Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	now := time.Now()
	if !b.mayFind(now) {
		t.Error("a server that has just started finds more")
	}
	b.hour, b.asked[ofAsks] = now, asksPerHour
	if b.mayFind(now) || !b.mayFind(now.Add(time.Hour)) {
		t.Error("the hour is spent, and the next one starts anew")
	}
	b.asked[ofAsks] = 0
	b.failed(fromPlayer, errors.New("youtube 403 refused"))
	if b.mayFind(now) {
		t.Error("YouTube refuses for now")
	}
}
