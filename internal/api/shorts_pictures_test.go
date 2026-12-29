package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
)

type picturesTaken struct {
	Shorts []recommender.ShortPictures `json:"shorts"`
}

// picturesAgainst answers for YouTube's pictures, and gives what the recommender receives.
func picturesAgainst(t *testing.T, missing string) (*shortsPictures, <-chan picturesTaken) {
	taken := make(chan picturesTaken, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got picturesTaken
		if r.URL.Path != "/v1/shorts/pictures" || json.NewDecoder(r.Body).Decode(&got) != nil {
			t.Errorf("asked %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
		taken <- got
	}))
	t.Cleanup(srv.Close)
	s := testCacheServer(t)
	s.proxyClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		res := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(r.URL.Path)), Request: r}
		if missing != "" && strings.Contains(r.URL.Path, missing) {
			res.StatusCode = http.StatusNotFound
		}
		return res, nil
	})}
	cfg := recommender.Config{ServiceURL: srv.URL, RequestTimeout: time.Second}
	s.rec = &recRelay{cfg: cfg, shorts: recommender.NewShorts(recommender.NewClient(cfg, http.DefaultClient), &recommender.Metrics{}, s.Log)}
	return newShortsPictures(s), taken
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func offeredByURL(shorts []recommend.ShortCandidate) (urls []string, by map[string]recommend.ShortCandidate) {
	by = map[string]recommend.ShortCandidate{}
	for _, c := range shorts {
		urls, by[c.Video.URL] = append(urls, c.Video.URL), c
	}
	return urls, by
}

func TestPicturesAreBroughtWholeAndOnce(t *testing.T) {
	shorts := shortsOf("wood", 3)
	_, second, _ := strings.Cut(shorts[1].Video.URL, "/shorts/")
	p, taken := picturesAgainst(t, second+"/hq3")
	urls, by := offeredByURL(shorts)
	p.bring(append(urls, "https://www.youtube.com/shorts/elsewhere00"), by)
	got := <-taken
	if len(got.Shorts) != 2 || got.Shorts[0].Key != shorts[0].Key || got.Shorts[1].Key != shorts[2].Key {
		t.Fatalf("brought %+v", got.Shorts)
	}
	for i, frame := range got.Shorts[0].Frames {
		if !strings.HasSuffix(string(frame), fmt.Sprintf("/hq%d.jpg", i+1)) {
			t.Errorf("moment %d is %s", i, frame)
		}
	}
	p.turns <- struct{}{}
	<-p.turns
	p.bring(urls, by)
	select {
	case again := <-taken:
		t.Errorf("brought again: %d", len(again.Shorts))
	case <-time.After(50 * time.Millisecond):
	}
}

func TestPicturesWaitForNobody(t *testing.T) {
	p, taken := picturesAgainst(t, "")
	urls, by := offeredByURL(shortsOf("wood", 20))
	for range picturesAtOnce {
		p.turns <- struct{}{}
	}
	p.bring(urls, by)
	<-p.turns
	p.bring(urls, by)
	if got := <-taken; len(got.Shorts) != picturesMost {
		t.Errorf("brought %d at once", len(got.Shorts))
	}
}
