package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/rueidis"
)

type sourceFunc func(*http.Request) *http.Response

func (f sourceFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func imageAnswer(status int, body, cacheControl string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"image/jpeg"}, "Cache-Control": {cacheControl}},
		Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

func askImage(s *Server, address string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.proxy(w, httptest.NewRequest("GET", "/proxy?url="+url.QueryEscape(address), nil))
	return w
}

func timeLeft(t *testing.T, key string) time.Duration {
	t.Helper()
	opt, err := rueidis.ParseURL(os.Getenv("TEST_DRAGONFLY_URL"))
	if err != nil {
		t.Fatal(err)
	}
	opt.DisableCache = true
	c, err := rueidis.NewClient(opt)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	seconds, err := c.Do(context.Background(), c.B().Ttl().Key(key).Build()).AsInt64()
	if err != nil {
		t.Fatal(err)
	}
	return time.Duration(seconds) * time.Second
}

// TestProxyAsksOnceForAnImage needs a Redis-compatible cache (TEST_DRAGONFLY_URL).
func TestProxyAsksOnceForAnImage(t *testing.T) {
	s := testCacheServer(t)
	picture := "\xff\xd8\xff\x00 raw bytes \x00\n"
	var asked atomic.Int32
	open := make(chan struct{})
	s.proxyClient = &http.Client{Transport: sourceFunc(func(r *http.Request) *http.Response {
		asked.Add(1)
		<-open
		return imageAnswer(200, picture, "public, max-age=7200")
	})}
	address := "https://i.ytimg.com/vi/" + contentPlaybackNonce() + "/hqdefault.jpg"
	var wait sync.WaitGroup
	for range 5 {
		wait.Go(func() {
			if w := askImage(s, address); w.Code != 200 || w.Body.String() != picture || w.Header().Get("Content-Type") != "image/jpeg" {
				t.Errorf("%d %q", w.Code, w.Body)
			}
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(open)
	wait.Wait()
	if n := asked.Load(); n != 1 {
		t.Fatalf("five viewers cost %d requests", n)
	}
	key := imageKey(address)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok, _ := s.Cache.Get(context.Background(), key); ok || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ttl := timeLeft(t, key); ttl > imageTrial {
		t.Fatalf("a new image is kept %s", ttl)
	}
	if w := askImage(s, address); w.Body.String() != picture || w.Header().Get("Cache-Control") != keptCacheHeader || asked.Load() != 1 {
		t.Fatalf("not served from the cache: %q, asked %d", w.Body, asked.Load())
	}
	for timeLeft(t, key) <= imageTrial {
		if time.Now().After(deadline.Add(2 * time.Second)) {
			t.Fatal("an image asked for again is not kept for the day")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestProxyDoesNotKeepEveryImage(t *testing.T) {
	s := testCacheServer(t)
	for name, answer := range map[string]func() *http.Response{
		"live":        func() *http.Response { return imageAnswer(200, "live", "public, max-age=30") },
		"placeholder": func() *http.Response { return imageAnswer(404, "grey", "public, max-age=7200") },
		"large": func() *http.Response {
			return imageAnswer(200, strings.Repeat("x", maxKeptImage+1), "public, max-age=7200")
		},
	} {
		var asked atomic.Int32
		s.proxyClient = &http.Client{Transport: sourceFunc(func(*http.Request) *http.Response {
			asked.Add(1)
			return answer()
		})}
		address := "https://i.ytimg.com/vi/" + contentPlaybackNonce() + "/hqdefault.jpg"
		for range 2 {
			want, _ := io.ReadAll(answer().Body)
			if w := askImage(s, address); w.Code != 200 || w.Body.String() != string(want) {
				t.Errorf("%s: %d, %d bytes", name, w.Code, w.Body.Len())
			}
		}
		if asked.Load() != 2 {
			t.Errorf("%s: asked %d times", name, asked.Load())
		}
	}
}

func TestDecodeKeptImageRejectsAnotherFormat(t *testing.T) {
	for _, v := range []string{"", "short", `{"contentType"`, "12345678\xff"} {
		if img, ok := decodeKeptImage(v); ok {
			t.Errorf("%q read as %+v", v, img)
		}
	}
}
