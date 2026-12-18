package youtube

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

type embedPage struct {
	calls atomic.Int32
	body  string
	delay time.Duration
}

func (e *embedPage) RoundTrip(r *http.Request) (*http.Response, error) {
	e.calls.Add(1)
	time.Sleep(e.delay)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(e.body)), Header: http.Header{}}, nil
}

func TestVisitorFetchesTheEmbedPageOnceForConcurrentCallers(t *testing.T) {
	page := &embedPage{body: strings.Repeat("x", 40000) + `"VISITOR_DATA":"Cgt2aXNpdG9y"` + strings.Repeat("y", 100000),
		delay: 50 * time.Millisecond}
	c := NewClientWithHTTP(&http.Client{Transport: page})
	var wg sync.WaitGroup
	got := make([]string, 16)
	for i := range got {
		wg.Go(func() { got[i] = c.Visitor(context.Background()) })
	}
	wg.Wait()
	for _, v := range got {
		if v != "Cgt2aXNpdG9y" {
			t.Fatalf("visitor %q", v)
		}
	}
	if n := page.calls.Load(); n != 1 {
		t.Fatalf("%d embed fetches", n)
	}
}

func TestVisitorDoesNotRetryAFailedFetchAtOnce(t *testing.T) {
	page := &embedPage{body: "no visitor here"}
	c := NewClientWithHTTP(&http.Client{Transport: page})
	for range 3 {
		if v := c.Visitor(context.Background()); v != "" {
			t.Fatalf("visitor %q", v)
		}
	}
	if n := page.calls.Load(); n != 1 {
		t.Fatalf("%d embed fetches", n)
	}
}

func TestScanVisitorAcrossSmallReads(t *testing.T) {
	page := strings.Repeat("a", 30000) + `"INNERTUBE_CLIENT_VERSION":"2.20261216.00.00"` + strings.Repeat("a", 40000) +
		`"VISITOR_DATA":"Cgt2aXNpdG9y"` + strings.Repeat("b", 1000)
	if v, ver := scanVisitor(iotest.HalfReader(strings.NewReader(page))); v != "Cgt2aXNpdG9y" || ver != "2.20261216.00.00" {
		t.Fatalf("visitor %q, version %q", v, ver)
	}
	if v, ver := scanVisitor(strings.NewReader("nothing")); v != "" || ver != "" {
		t.Fatalf("visitor %q, version %q", v, ver)
	}
}

func TestWebCallsCarryTheVersionTheEmbedPageNamed(t *testing.T) {
	f := &embedThenPlayer{}
	c := NewClientWithHTTP(&http.Client{Transport: f})
	if v := c.WebVersion(); v != webVersion {
		t.Fatalf("before the embed page: %q", v)
	}
	if _, err := c.call(context.Background(), Web, "player", map[string]any{"videoId": "x"}, nil); err != nil {
		t.Fatal(err)
	}
	client, _ := f.sent["context"].(map[string]any)["client"].(map[string]any)
	if client["clientVersion"] != "2.20991231.00.00" || f.header != "2.20991231.00.00" || c.WebVersion() != "2.20991231.00.00" {
		t.Fatalf("sent %v, header %q", client["clientVersion"], f.header)
	}
}

type embedThenPlayer struct {
	sent   map[string]any
	header string
}

func (f *embedThenPlayer) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{}`
	if strings.Contains(r.URL.Path, "/embed/") {
		body = `"INNERTUBE_CLIENT_VERSION":"2.20991231.00.00","VISITOR_DATA":"Cgt2aXNpdG9y"`
	} else {
		f.header = r.Header.Get("X-YouTube-Client-Version")
		json.NewDecoder(r.Body).Decode(&f.sent)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}
