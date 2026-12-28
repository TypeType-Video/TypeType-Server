package youtube

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type routes map[string]func(*http.Request) *http.Response

func (m routes) RoundTrip(r *http.Request) (*http.Response, error) {
	for path, f := range m {
		if strings.HasPrefix(r.URL.Path, path) {
			return f(r), nil
		}
	}
	return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func body(s string) func(*http.Request) *http.Response {
	return func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(s)), Request: r}
	}
}

func TestShortsAfter(t *testing.T) {
	c := NewClientWithHTTP(&http.Client{Transport: routes{"/youtubei/v1/reel/reel_watch_sequence": body(`{"entries":[
{"command":{"reelWatchEndpoint":{"videoId":"aaaaaaaaaaa"}}},{"command":{"reelWatchEndpoint":{"videoId":"bbbbbbbbbbb"}}},{"command":{}},
{"command":{"reelWatchEndpoint":{"videoId":"ddddddddddd","adClientParams":{"isAd":true}}}}]}`)}})
	got, err := c.ShortsAfter(t.Context(), "aaaaaaaaaaa")
	if err != nil || len(got) != 1 || got[0] != "bbbbbbbbbbb" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestShortsForAnyone(t *testing.T) {
	c := NewClientWithHTTP(&http.Client{Transport: routes{
		"/youtubei/v1/reel/reel_item_watch": body(`{"replacementEndpoint":{"reelWatchEndpoint":{"videoId":"aaaaaaaaaaa"}},"sequenceContinuation":"next"}`),
		"/youtubei/v1/reel/reel_watch_sequence": func(r *http.Request) *http.Response {
			if b, _ := io.ReadAll(r.Body); !strings.Contains(string(b), `"sequenceParams":"next"`) {
				t.Errorf("asked with %s", b)
			}
			return body(`{"entries":[{"command":{"reelWatchEndpoint":{"videoId":"bbbbbbbbbbb"}}}]}`)(r)
		}}})
	got, err := c.ShortsForAnyone(t.Context())
	if err != nil || strings.Join(got, " ") != "aaaaaaaaaaa bbbbbbbbbbb" {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestShortCards(t *testing.T) {
	const card = `{"playlistPanelVideoRenderer":{"videoId":"%","title":{"simpleText":"A Short"},"lengthText":{"simpleText":"0:29"},
"shortBylineText":{"runs":[{"text":"Someone","navigationEndpoint":{"browseEndpoint":{"browseId":"UCL7N5wBrbp0J4vU46KWTWtQ"}}}]}}}`
	c := NewClientWithHTTP(&http.Client{Transport: routes{
		"/watch_videos": func(r *http.Request) *http.Response {
			if r.URL.Query().Get("video_ids") != "aaaaaaaaaaa,bbbbbbbbbbb" {
				t.Errorf("asked for %q", r.URL.RawQuery)
			}
			return &http.Response{StatusCode: 303, Header: http.Header{"Location": {"https://www.youtube.com/watch?v=aaaaaaaaaaa&list=TLGGx"}}, Body: http.NoBody, Request: r}
		},
		"/youtubei/v1/next": body(`{"contents":{"twoColumnWatchNextResults":{"playlist":{"playlist":{"contents":[` +
			strings.Replace(card, "%", "aaaaaaaaaaa", 1) + "," + strings.Replace(card, "%", "ccccccccccc", 1) + `]}}}}}`)}})
	got, err := c.ShortCards(t.Context(), []string{"aaaaaaaaaaa", "bbbbbbbbbbb"})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if v := got[0]; v.URL != WatchURL("aaaaaaaaaaa") || v.UploaderName != "Someone" || v.Duration != 29 || !v.IsShortFormContent {
		t.Errorf("wrong card: %+v", v)
	}
}

func TestAnExitThatAskedTooMuchIsToldApart(t *testing.T) {
	status := 204
	c := NewClientWithHTTP(&http.Client{Transport: routes{"/watch_videos": func(r *http.Request) *http.Response {
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {"https://www.youtube.com/watch?v=aaaaaaaaaaa"}}, Body: http.NoBody, Request: r}
	}}})
	if _, err := c.ShortCards(t.Context(), []string{"aaaaaaaaaaa"}); !errors.Is(err, ErrTired) {
		t.Errorf("an empty answer is %v", err)
	}
	status = 303
	if _, err := c.ShortCards(t.Context(), []string{"aaaaaaaaaaa"}); err == nil || errors.Is(err, ErrTired) {
		t.Errorf("unknown videos are %v", err)
	}
}

func TestSearchShortsAsVideos(t *testing.T) {
	c := NewClientWithHTTP(&http.Client{Transport: answers(`{"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[
{"itemSectionRenderer":{"contents":[{"videoRenderer":{"videoId":"aaaaaaaaaaa","title":{"runs":[{"text":"A Short"}]},
"navigationEndpoint":{"reelWatchEndpoint":{"videoId":"aaaaaaaaaaa"}}}},{"videoRenderer":{"videoId":"bbbbbbbbbbb","title":{"runs":[{"text":"A video"}]},
"navigationEndpoint":{"watchEndpoint":{"videoId":"bbbbbbbbbbb"}}}}]}}]}}}}}`)})
	got, err := c.SearchShorts(t.Context(), "rifle")
	if err != nil || len(got) != 1 || got[0].URL != WatchURL("aaaaaaaaaaa") || !got[0].IsShortFormContent {
		t.Fatalf("got %+v, %v", got, err)
	}
}
