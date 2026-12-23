package youtube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type flakyInnertube struct {
	posts, fail atomic.Int32
}

func (f *flakyInnertube) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/youtubei/") {
		f.posts.Add(1)
		if f.fail.Add(-1) >= 0 {
			return nil, errors.New("remote error: tls: protocol version not supported")
		}
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: http.Header{}}, nil
}

func TestCallRetriesOnceAfterATransportError(t *testing.T) {
	rt := &flakyInnertube{}
	rt.fail.Store(1)
	c := NewClientWithHTTP(&http.Client{Transport: rt})
	res, err := c.Call(context.Background(), Web, "browse", map[string]any{"browseId": "UC"})
	if err != nil || res["ok"] != true {
		t.Fatalf("res %v err %v", res, err)
	}
	if n := rt.posts.Load(); n != 2 {
		t.Fatalf("%d posts", n)
	}
}

func TestCallGivesUpAfterTheSecondTransportError(t *testing.T) {
	rt := &flakyInnertube{}
	rt.fail.Store(5)
	c := NewClientWithHTTP(&http.Client{Transport: rt})
	if _, err := c.Call(context.Background(), Web, "browse", map[string]any{"browseId": "UC"}); err == nil {
		t.Fatal("no error")
	}
	if n := rt.posts.Load(); n != 2 {
		t.Fatalf("%d posts", n)
	}
}

func TestACutCallWaitsForTheEgressBeforeItIsSentAgain(t *testing.T) {
	rt := &flakyInnertube{}
	rt.fail.Store(1)
	c := NewClientWithHTTP(&http.Client{Transport: rt})
	waits := 0
	c.OnCut(func(context.Context) {
		if waits++; waits == 1 && rt.posts.Load() != 1 {
			t.Errorf("waited after %d posts", rt.posts.Load())
		}
	})
	for range 2 {
		if _, err := c.Call(context.Background(), Web, "browse", map[string]any{"browseId": "UC"}); err != nil {
			t.Fatal(err)
		}
	}
	if waits != 1 {
		t.Fatalf("waited %d times, want once, after the cut", waits)
	}
	rt.fail.Store(2)
	if _, err := c.Call(context.Background(), Web, "browse", map[string]any{"browseId": "UC"}); !errors.Is(err, ErrCut) {
		t.Fatalf("got %v, want a lost connection told from a refusal", err)
	}
}
