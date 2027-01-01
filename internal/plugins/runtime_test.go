package plugins

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func search(t *testing.T, m *module, q string) (*SearchPage, *Error) {
	t.Helper()
	var out SearchPage
	if err := m.call(context.Background(), FnSearch, SearchRequest{Query: q}, &out); err != nil {
		return nil, err
	}
	if err := check(m.policy(), &out); err != nil {
		return nil, pluginErr(m.ref, FnSearch, CodeInvalidOutput, err.Error())
	}
	return &out, nil
}

func TestLoadReadsManifestAndSettings(t *testing.T) {
	m := loadFixture(t, testRuntime(Limits{}), "good", map[string]any{"hosts": []any{"https://Tube.Example.ORG/", "bad host"}})
	if m.ref != (Ref{ID: "dev.typetype.fixture", Name: "Fixture", Version: "1.0.0"}) {
		t.Fatalf("ref = %+v", m.ref)
	}
	if len(m.policy().Fetch) != 1 || m.policy().Fetch[0] != "tube.example.org" {
		t.Fatalf("fetch policy = %v", m.policy().Fetch)
	}
	m2 := loadFixture(t, testRuntime(Limits{}), "good", map[string]any{"hosts": []any{"tube.example.org"}})
	page, err := search(t, m2, "config")
	if err != nil || page.Items[0].URL != "https://videos.example.org/w/tube.example.org" {
		t.Fatalf("config = %+v %v", page, err)
	}
}

func TestLoadRejectsBadPlugins(t *testing.T) {
	rt := testRuntime(Limits{})
	if _, err := rt.Load(context.Background(), []byte("not wasm"), nil); err == nil || !strings.HasPrefix(err.Error(), "compile") {
		t.Fatalf("garbage: %v", err)
	}
	if _, err := rt.Load(context.Background(), fixture(t, "bad-manifest"), nil); err == nil || !strings.Contains(err.Error(), "manifest: id") {
		t.Fatalf("bad manifest: %v", err)
	}
}

func TestSearchCleansMarkup(t *testing.T) {
	m := loadFixture(t, testRuntime(Limits{}), "good", nil)
	page, err := search(t, m, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].Title != "Video 1" || page.NextPage != "p2" {
		t.Fatalf("page = %+v", page)
	}
}

func TestHostileCallsFailAlone(t *testing.T) {
	m := loadFixture(t, testRuntime(Limits{CallTime: 3 * time.Second, MaxPages: 256}), "good", nil)
	cases := []struct{ query, code, detail string }{
		{"loop", CodeTimeout, "no answer within 3s"},
		{"oom", CodeError, "trap"},
		{"trap", CodeError, "trap"},
		{"javascript", CodeInvalidOutput, `items[0].url: "javascript:" rejected, https required`},
		{"http", CodeInvalidOutput, `items[1].thumbnailUrl: "http:" rejected, https required`},
		{"garbage", CodeInvalidOutput, "not a JSON response"},
		{"huge", CodeInvalidOutput, "output over"},
		{"badcode", CodeInvalidOutput, "not a protocol error code"},
		{"notfound", CodeNotFound, "no such thing"},
	}
	for _, c := range cases {
		start := time.Now()
		_, err := search(t, m, c.query)
		if err == nil || err.Code != c.code || !strings.Contains(err.Detail, c.detail) {
			t.Fatalf("%s: got %+v", c.query, err)
		}
		if time.Since(start) > 6*time.Second {
			t.Fatalf("%s took %s", c.query, time.Since(start))
		}
		if page, err := search(t, m, "hello"); err != nil || len(page.Items) != 2 {
			t.Fatalf("after %s the plugin is broken: %v", c.query, err)
		}
	}
}

func TestBusyPluginTimesOutWithoutBlocking(t *testing.T) {
	m := loadFixture(t, testRuntime(Limits{CallTime: 3 * time.Second, Instances: 1}), "good", nil)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		search(t, m, "loop")
	}()
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	_, err := search(t, m, "hello")
	if err == nil || err.Code != CodeTimeout || !strings.Contains(err.Detail, "busy") {
		t.Fatalf("busy = %+v", err)
	}
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Fatalf("waited %s", d)
	}
	wg.Wait()
}

func TestKVIsPrefixedPerPlugin(t *testing.T) {
	kv := &MemoryKV{}
	rt := NewRuntime(Limits{}, kv, quiet, "", filepath.Join(fixtureDir, "cache"))
	m, err := rt.Load(context.Background(), fixture(t, "good"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close(context.Background())
	page, cerr := search(t, m, "kv")
	if cerr != nil || page.Items[0].URL != "https://videos.example.org/w/stored" {
		t.Fatalf("kv = %+v %v", page, cerr)
	}
	if _, ok, _ := kv.Get(context.Background(), "plugin:dev.typetype.fixture:k"); !ok {
		t.Fatal("key not under the plugin prefix")
	}
}

func TestFetchOutsidePolicyIsRefused(t *testing.T) {
	m := loadFixture(t, testRuntime(Limits{}), "good", nil)
	page, err := search(t, m, "fetch https://evil.example.net/")
	if err != nil || page.Items[0].URL != "https://videos.example.org/w/error-forbidden_host" {
		t.Fatalf("fetch = %+v %v", page, err)
	}
}

func TestVideoValidation(t *testing.T) {
	m := loadFixture(t, testRuntime(Limits{}), "good", nil)
	get := func(path string) (*Video, error) {
		var v Video
		if err := m.call(context.Background(), FnVideo, URLRequest{URL: "https://videos.example.org/w/" + path}, &v); err != nil {
			return nil, err
		}
		return &v, check(m.policy(), &v)
	}
	v, err := get("1")
	if err != nil || v.Description != "Hello\nworld\n" || v.Streams.HLS == "" {
		t.Fatalf("video = %+v %v", v, err)
	}
	if _, err := get("nostreams"); err == nil || !strings.Contains(err.Error(), "video.streams: no hls, dash or files") {
		t.Fatalf("nostreams: %v", err)
	}
	if _, err := get("evilmedia"); err == nil || !strings.Contains(err.Error(), "host evil.example.net is not in network.media") {
		t.Fatalf("evilmedia: %v", err)
	}
}

func TestFetchAllRunsTogetherAndDropsSlowSources(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, _ := time.ParseDuration(strings.TrimPrefix(r.URL.Path, "/"))
		time.Sleep(d)
		w.Write([]byte(r.URL.Path[1:]))
	}))
	defer ts.Close()
	rt := testRuntime(Limits{})
	rt.env.fetch = testFetcher(ts)
	m := loadFixture(t, rt, "good", nil)
	started := time.Now()
	page, err := search(t, m, "fetchall https://api.example.org/400ms https://api.example.org/400ms https://api.example.org/3s https://evil.example.net/")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range page.Items {
		got = append(got, strings.TrimPrefix(it.URL, "https://videos.example.org/w/"))
	}
	if strings.Join(got, " ") != "400ms 400ms error-timeout error-forbidden_host" {
		t.Fatalf("items = %v", got)
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("requests ran one after the other: %s", took)
	}
	many := "fetchall" + strings.Repeat(" https://api.example.org/0s", maxFetchBatch+1)
	if page, err := search(t, m, many); err != nil || page.Items[0].URL != "https://videos.example.org/w/error-bad_request" {
		t.Fatalf("too many = %+v %v", page, err)
	}
}
