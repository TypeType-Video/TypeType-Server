package recommender

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestOpeningVideosNeverWaitsForASlowRecommender(t *testing.T) {
	batches, release := make(chan []CatalogueVideo, 64), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var body struct {
			Videos []CatalogueVideo `json:"videos"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		batches <- body.Videos
		<-release
	}))
	defer srv.Close()
	defer close(release)
	c := NewCatalogue(NewClient(Config{ServiceURL: srv.URL, RequestTimeout: 2 * time.Second}, nil),
		func(context.Context) (Admin, error) { return Admin{Enabled: true}, nil })
	started := time.Now()
	for range 1000 {
		c.Add(CatalogueVideo{URL: "https://www.youtube.com/watch?v=aaaaaaaaaaa", Category: "Music", Description: strings.Repeat("é", 1000)})
	}
	if spent := time.Since(started); spent > 500*time.Millisecond {
		t.Errorf("1000 opened videos waited %v for the recommender", spent)
	}
	select {
	case batch := <-batches:
		if len(batch) != catalogueBatch || utf8.RuneCountInString(batch[0].Description) != catalogueDescription {
			t.Errorf("a batch of %d videos, description of %d", len(batch), utf8.RuneCountInString(batch[0].Description))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("nothing reached the recommender")
	}
}

func TestNoRecommenderNoCatalogue(t *testing.T) {
	c := NewCatalogue(NewClient(Config{}, nil), nil)
	c.Add(CatalogueVideo{URL: "https://www.youtube.com/watch?v=aaaaaaaaaaa", Category: "Music"})
	if len(c.queue) != 0 {
		t.Error("facts kept for a recommender that is not installed")
	}
}
