package youtube

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestShortsTagged(t *testing.T) {
	const card = `{"richItemRenderer":{"content":{"shortsLockupViewModel":{"overlayMetadata":{"secondaryText":{"content":"1.2M views"}},
"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"%"}}}}}}}`
	const next = `{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"page2"}}}}`
	var asked []string
	c := NewClientWithHTTP(&http.Client{Transport: routes{"/youtubei/v1/browse": func(r *http.Request) *http.Response {
		b, _ := io.ReadAll(r.Body)
		asked = append(asked, string(b))
		if len(asked) == 1 {
			return body(`{"contents":{"twoColumnBrowseResultsRenderer":{"tabs":[{},{"tabRenderer":{"content":{"richGridRenderer":{"contents":[` +
				strings.Replace(card, "%", "aaaaaaaaaaa", 1) + "," + next + `]}}}}]}}}`)(r)
		}
		return body(`{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[` + strings.Replace(card, "%", "bbbbbbbbbbb", 1) + `]}}]}`)(r)
	}}})
	first, page, err := c.ShortsTagged(t.Context(), "Street food", "")
	if err != nil || len(first) != 1 || first[0].URL != WatchURL("aaaaaaaaaaa") || first[0].ViewCount != 1200000 || page != "page2" {
		t.Fatalf("got %+v, %q, %v", first, page, err)
	}
	second, page, err := c.ShortsTagged(t.Context(), "Street food", page)
	if err != nil || len(second) != 1 || second[0].URL != WatchURL("bbbbbbbbbbb") || page != "" {
		t.Fatalf("got %+v, %q, %v", second, page, err)
	}
	if !strings.Contains(asked[0], `"params":"6gUOCgpzdHJlZXRmb29kGAM="`) || !strings.Contains(asked[1], `"continuation":"page2"`) {
		t.Errorf("asked with %q", asked)
	}
	if got, _, err := c.ShortsTagged(t.Context(), "!?", ""); len(got) != 0 || err != nil || len(asked) != 2 {
		t.Error("a subject without a letter has no hashtag to ask for")
	}
}
