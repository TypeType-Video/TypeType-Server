package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

type watchCalls struct {
	mu     sync.Mutex
	player map[string]any
}

func (f *watchCalls) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/player") && r.Header.Get("X-YouTube-Client-Name") == "1" {
		f.mu.Lock()
		json.NewDecoder(r.Body).Decode(&f.player)
		f.mu.Unlock()
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`)), Header: http.Header{}}, nil
}

func TestWatchPlayerCarriesTheSignatureTimestamp(t *testing.T) {
	f := &watchCalls{}
	c := NewClientWithHTTP(&http.Client{Transport: f})
	asked := 0
	c.UseSignatureTimestamp(func(context.Context) (int64, error) { asked++; return 20801, nil })
	for range 2 {
		if _, err := c.FetchWatch(context.Background(), "vid"); err != nil {
			t.Fatal(err)
		}
	}
	sts, _ := f.player["playbackContext"].(map[string]any)["contentPlaybackContext"].(map[string]any)["signatureTimestamp"].(float64)
	if sts != 20801 || asked != 1 {
		t.Fatalf("sent %v, asked %d times", f.player["playbackContext"], asked)
	}
}

func TestAFailedSignatureAskWaitsBeforeTheNext(t *testing.T) {
	c := NewClientWithHTTP(&http.Client{Transport: &watchCalls{}})
	asked := 0
	c.UseSignatureTimestamp(func(context.Context) (int64, error) { asked++; return 0, errors.New("down") })
	for range 3 {
		if v := c.signatureTimestamp(context.Background()); v != 0 {
			t.Fatalf("got %d", v)
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times", asked)
	}
}
