package youtube

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const shelfAnswer = `{"contents":{"twoColumnWatchNextResults":{"secondaryResults":{"secondaryResults":{"results":[
{"reelShelfRenderer":{"items":[{"shortsLockupViewModel":{
"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"3jOPks7goKk",
"params":"CC0wAroBGFVDTDdONXdCcmJwMEo0dlU0NktXVFd0UQ%3D%3D"}}},
"overlayMetadata":{"primaryText":{"content":"Can You 3D Print Morph?"},
"secondRow":{"metadataParts":[{"text":{"content":"2.4M ukubukwa"}}]}},
"thumbnailViewModel":{"thumbnailViewModel":{"image":{"sources":[
{"url":"https://i.ytimg.com/vi/3jOPks7goKk/small.jpg"},{"url":"https://i.ytimg.com/vi/3jOPks7goKk/large.jpg"}]}}}}}]}}]}}}}}`

func TestShortsBesideAVideo(t *testing.T) {
	var n map[string]any
	if err := json.Unmarshal([]byte(shelfAnswer), &n); err != nil {
		t.Fatal(err)
	}
	w := &Watch{}
	parseNext(w, n, time.Now())
	if len(w.Related) != 0 || len(w.RelatedShorts) != 1 {
		t.Fatalf("videos %d, shorts %d", len(w.Related), len(w.RelatedShorts))
	}
	v := w.RelatedShorts[0]
	if !v.IsShortFormContent || v.URL != WatchURL("3jOPks7goKk") || v.Title != "Can You 3D Print Morph?" {
		t.Errorf("wrong Short: %+v", v)
	}
	if v.UploaderURL != ChannelURL("UCL7N5wBrbp0J4vU46KWTWtQ") {
		t.Errorf("channel %q", v.UploaderURL)
	}
	if v.ViewCount != 2_400_000 || v.ThumbnailURL != "https://i.ytimg.com/vi/3jOPks7goKk/large.jpg" {
		t.Errorf("views %d, picture %q", v.ViewCount, v.ThumbnailURL)
	}
}

func TestReelChannelWithoutChannel(t *testing.T) {
	for _, p := range []string{"", "%", "CC0wAg==", "ugEYVUM="} {
		if got := reelChannel(p); got != "" {
			t.Errorf("%q gave %q", p, got)
		}
	}
}

func TestSearchShorts(t *testing.T) {
	const card = `{"shortsLockupViewModel":{"onTap":{"innertubeCommand":{"reelWatchEndpoint":{"videoId":"%s"}}},
"overlayMetadata":{"primaryText":{"content":"A Short"}}}}`
	answer := `{"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[
{"gridShelfViewModel":{"contents":[` + strings.Replace(card, "%s", "3jOPks7goKk", 1) + `]}},{"videoRenderer":{"videoId":"aqz-KE-bpKQ"}},
{"gridShelfViewModel":{"contents":[` + strings.Replace(card, "%s", "4jOPks7goKk", 1) + `]}}]}}]}}}}}`
	c := NewClientWithHTTP(&http.Client{Transport: answers(answer)})
	got, err := c.SearchShorts(t.Context(), "science")
	if err != nil || len(got) != 2 || got[1].URL != WatchURL("4jOPks7goKk") || !got[1].IsShortFormContent {
		t.Fatalf("got %+v, %v", got, err)
	}
}

type answers string

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(a))), Request: r}, nil
}
