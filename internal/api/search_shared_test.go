package api

import (
	"net/http"
	"sync/atomic"
	"testing"

	"typetype.dev/server/internal/bilibili"
	"typetype.dev/server/internal/youtube"
)

// The page of a search is shared for a few seconds between everyone who asks for it.
func TestTheFilterOfOnePersonLeavesTheSharedSearchAlone(t *testing.T) {
	shared := youtube.SearchPage{
		Items:    []youtube.VideoItem{{ID: "one"}, {ID: "two"}, {ID: "three"}},
		Channels: []youtube.ChannelResult{{URL: "https://www.youtube.com/channel/a"}, {URL: "https://www.youtube.com/channel/b"}},
	}
	mine := shared
	restrictSearch(&mine, func(v youtube.VideoItem) bool { return v.ID == "one" }, &accessProfile{})
	for i, id := range []string{"one", "two", "three"} {
		if shared.Items[i].ID != id {
			t.Fatalf("place %d of the shared page became %s", i, shared.Items[i].ID)
		}
	}
	if shared.Channels[0].URL != "https://www.youtube.com/channel/a" || shared.Channels[1].URL != "https://www.youtube.com/channel/b" {
		t.Fatalf("shared channels: %+v", shared.Channels)
	}
}

type countedAnswers struct {
	answers
	calls atomic.Int32
}

func (c *countedAnswers) RoundTrip(r *http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return c.answers.RoundTrip(r)
}

func TestBilibiliIsAskedOnceForTheSamePage(t *testing.T) {
	bili := &countedAnswers{answers: answers{
		"/finger/spi":                `{"code":0,"data":{"b_3":"a","b_4":"b"}}`,
		"GenWebTicket":               `{"code":0,"data":{"ticket":"t","created_at":4000000000,"ttl":100}}`,
		"/x/series/series?":          `{"code":0,"data":{"meta":{"mid":77,"name":"Trips","total":1}}}`,
		"/x/series/archives?mid":     `{"code":0,"data":{"archives":[{"bvid":"BV1JEfCBKE1g","title":"One","duration":60}]}}`,
		"/x/web-interface/card":      `{"code":0,"data":{"card":{"name":"Lao"}}}`,
		"/x/web-interface/nav":       `{"code":-101,"data":{"wbi_img":{"img_url":"https://i0.example/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.example/4932caff0ff746eab6f01bf08b70ac45.png"}}}`,
		"/search/type":               `{"code":0,"data":{"result":[{"type":"video","bvid":"BV1JEfCBKE1g","title":"One"}]}}`,
		"/x/web-interface/wbi/searc": `{"code":0,"data":{"result":[{"type":"video","bvid":"BV1JEfCBKE1g","title":"One"}]}}`,
	}}
	s := testCacheServer(t)
	s.bili = bilibili.NewClient(&http.Client{Transport: bili})
	list := "https://space.bilibili.com/77/lists/4684427?type=series"
	if _, err := s.publicPlaylist(t.Context(), list, ""); err != nil {
		t.Fatal(err)
	}
	asked := bili.calls.Load()
	if p, err := s.publicPlaylist(t.Context(), list, ""); err != nil || len(p.Videos) != 1 || bili.calls.Load() != asked {
		t.Fatalf("the same playlist: %d videos, %d new calls, %v", len(p.Videos), bili.calls.Load()-asked, err)
	}

	sel := searchSelection{content: &filterItem{name: "videos", query: "search_type=video"}}
	if p, f := s.cachedSearch(t.Context(), 5, "shared trips", sel, ""); f != nil || len(p.Items) != 1 {
		t.Fatalf("search: %+v %+v", p.Items, f)
	}
	asked = bili.calls.Load()
	if p, f := s.cachedSearch(t.Context(), 5, "shared trips", sel, ""); f != nil || len(p.Items) != 1 || bili.calls.Load() != asked {
		t.Fatalf("the same search: %d results, %d new calls", len(p.Items), bili.calls.Load()-asked)
	}
	if _, f := s.cachedSearch(t.Context(), 5, "shared trips", sel, "bili1.nothing"); f == nil || !f.bad {
		t.Fatalf("an unknown page is refused: %+v", f)
	}
}
