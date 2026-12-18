package api

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"typetype.dev/server/internal/bilibili"
	"typetype.dev/server/internal/youtube"
)

type answers map[string]string

func (a answers) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"code":0,"data":{}}`
	for part, text := range a {
		if strings.Contains(r.URL.String(), part) {
			body = text
		}
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestABilibiliSeriesIsAPublicPlaylist(t *testing.T) {
	s := &Server{bili: bilibili.NewClient(&http.Client{Transport: answers{
		"/finger/spi":            `{"code":0,"data":{"b_3":"a","b_4":"b"}}`,
		"GenWebTicket":           `{"code":0,"data":{"ticket":"t","created_at":4000000000,"ttl":100}}`,
		"/x/series/series?":      `{"code":0,"data":{"meta":{"mid":546195,"name":"Trips","total":31}}}`,
		"/x/series/archives?mid": `{"code":0,"data":{"archives":[{"bvid":"BV1JEfCBKE1g","title":"One","pic":"http://i0.example/a.jpg","duration":60,"pubdate":1771923600,"stat":{"view":7}}]}}`,
		"/x/web-interface/card":  `{"code":0,"data":{"card":{"name":"Lao","face":"http://i0.example/f.jpg"}}}`,
	}})}
	p, err := s.publicPlaylist(t.Context(), "https://space.bilibili.com/546195/lists/4684427?type=series", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Playlist.Title != "Trips" || p.Playlist.UploaderName != "Lao" || p.Playlist.StreamCount != 31 || p.Playlist.PlaylistType != "series" ||
		p.Playlist.ThumbnailURL != "https://i0.example/a.jpg" || p.Playlist.URL != "https://www.bilibili.com/medialist/play/546195?business=space_series&business_id=4684427" {
		t.Fatalf("playlist: %+v", p.Playlist)
	}
	if len(p.Videos) != 1 || p.Videos[0].ViewCount != 7 || p.Videos[0].UploaderURL != "https://space.bilibili.com/546195" {
		t.Fatalf("videos: %+v", p.Videos)
	}
	if p.NextPage == nil || *p.NextPage != "list1.2" {
		t.Fatalf("31 videos need a second page: %v", p.NextPage)
	}
	if p, err = s.publicPlaylist(t.Context(), p.Playlist.URL, *p.NextPage); err != nil || p.NextPage != nil {
		t.Fatalf("second page: %v %v", p.NextPage, err)
	}
	if _, err := s.publicPlaylist(t.Context(), p.Playlist.URL, "other"); !errors.Is(err, youtube.ErrBadPage) {
		t.Fatalf("unknown page token: %v", err)
	}
}
