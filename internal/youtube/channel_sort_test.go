package youtube

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// fakeBrowse answers every browse call with one page and keeps what was asked.
type fakeBrowse struct {
	answer string
	sent   []map[string]any
}

func (f *fakeBrowse) RoundTrip(r *http.Request) (*http.Response, error) {
	body := ""
	if strings.HasSuffix(r.URL.Path, "/browse") {
		var sent map[string]any
		json.NewDecoder(r.Body).Decode(&sent)
		f.sent = append(f.sent, sent)
		body = f.answer
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

const (
	testChannel = "https://www.youtube.com/channel/UCDAck-gFPTrgTx_qp59-bQA"
	foundVideo  = `{"videoRenderer":{"videoId":"abcdefghijk","title":{"simpleText":"A video"}}}`
	nextToken   = `{"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"NEXT"}}}}`
)

func TestSortTokenIsTheOneOfYouTubesChips(t *testing.T) {
	plain, _ := url.QueryUnescape(sortToken("UCDAck-gFPTrgTx_qp59-bQA", channelSorts["popular"]))
	raw, err := base64.URLEncoding.DecodeString(plain)
	if err != nil {
		t.Fatal(err)
	}
	_, inner, ok := strings.Cut(string(raw), "UCDAck-gFPTrgTx_qp59-bQA\x1aH")
	if !ok || !strings.HasPrefix(string(raw), "\xe2\xa9\x85\xb2\x02d\x12\x18") {
		t.Fatalf("token %q", raw)
	}
	inner, _ = url.QueryUnescape(inner)
	tab, err := base64.StdEncoding.DecodeString(inner)
	if err != nil || !strings.HasPrefix(string(tab), "\xf2\x06\x2e\x1a\x2c\x7a\x2a\x42\x28\x0a\x24") || !strings.HasSuffix(string(tab), "\x18\x02") {
		t.Fatalf("tab %q, err %v", tab, err)
	}
}

func TestSortedChannelKeepsTheHeaderAndReplacesTheVideos(t *testing.T) {
	f := &fakeBrowse{answer: `{"onResponseReceivedActions":[{"reloadContinuationItemsCommand":{"continuationItems":[{"richItemRenderer":{"content":` +
		foundVideo + `}},` + nextToken + `]}}]}`}
	c := NewClientWithHTTP(&http.Client{Transport: f})
	old := "latest"
	header := &Channel{Name: "Dreams", SubscriberCount: 12, Videos: []VideoItem{{Title: "Newest"}}, NextPage: &old}

	got, err := c.SortedChannel(context.Background(), testChannel, "oldest", header)

	if err != nil || len(got.Videos) != 1 || got.Videos[0].Title != "A video" || got.Videos[0].UploaderName != "Dreams" {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if got.SubscriberCount != 12 || got.NextPage == nil || *got.NextPage == old || header.Videos[0].Title != "Newest" {
		t.Fatalf("got %+v, header %+v", got, header)
	}
}

func TestChannelSearchAsksForItsWordsAndPagesOn(t *testing.T) {
	section := `{"itemSectionRenderer":{"contents":[` + foundVideo + `]}}`
	f := &fakeBrowse{answer: `{"contents":{"twoColumnBrowseResultsRenderer":{"tabs":[{"tabRenderer":{"title":"Home"}},{"expandableTabRenderer":` +
		`{"selected":true,"content":{"sectionListRenderer":{"contents":[` + section + `,` + nextToken + `]}}}}]}}}`}
	c := NewClientWithHTTP(&http.Client{Transport: f})

	got, err := c.Channel(context.Background(), testChannel+"/search?query=learn+docker", "")

	if err != nil || len(got.Videos) != 1 || got.NextPage == nil {
		t.Fatalf("got %+v, err %v", got, err)
	}
	if f.sent[0]["query"] != "learn docker" || f.sent[0]["browseId"] != "UCDAck-gFPTrgTx_qp59-bQA" || f.sent[0]["params"] != tabParams["search"] {
		t.Fatalf("sent %v", f.sent[0])
	}

	f.answer = `{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[` + section + `]}}]}`
	more, err := c.Channel(context.Background(), testChannel+"/search?query=learn+docker", *got.NextPage)

	if err != nil || len(more.Videos) != 1 || more.NextPage != nil || f.sent[1]["continuation"] != "NEXT" {
		t.Fatalf("got %+v, sent %v, err %v", more, f.sent[1], err)
	}
}
