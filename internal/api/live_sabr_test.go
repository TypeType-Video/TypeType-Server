package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"typetype.dev/server/internal/sabr"
	"typetype.dev/server/internal/youtube"
)

func vp9(itag, width, height int) sabr.Format {
	return sabr.Format{Itag: itag, MimeType: `video/webm; codecs="vp9"`, Width: width, Height: height}
}

func TestLiveUsesSabrOnlyAboveHLS(t *testing.T) {
	for name, c := range map[string]struct {
		in   sabr.Info
		want bool
	}{
		"2160p live":          {sabr.Info{Broadcast: true, Formats: []sabr.Format{vp9(248, 1920, 1080), vp9(313, 3840, 2160)}}, true},
		"1080p live":          {sabr.Info{Broadcast: true, Formats: []sabr.Format{vp9(248, 1920, 1080)}}, false},
		"vertical 1080p live": {sabr.Info{Broadcast: true, Formats: []sabr.Format{vp9(248, 1080, 1920)}}, false},
		"recording":           {sabr.Info{Broadcast: true, PostLive: true, Formats: []sabr.Format{vp9(313, 3840, 2160)}}, false},
		"video":               {sabr.Info{Formats: []sabr.Format{vp9(313, 3840, 2160)}}, false},
	} {
		if got := beatsLiveHLS(&c.in); got != c.want {
			t.Fatalf("%s: got %v", name, got)
		}
	}
}

func TestLiveIsKnownWithoutItsPage(t *testing.T) {
	live := &sabr.Info{Broadcast: true, HlsURL: "https://example.invalid/live.m3u8", Formats: []sabr.Format{vp9(313, 3840, 2160)}}
	live.Meta.IsLive = true
	for name, page := range map[string]*youtube.Watch{"no page": nil, "a refused page": {}} {
		resp := buildStream("v", "", page, live)
		if !resp.IsLive || resp.StreamType != "live_stream" || resp.HlsURL == "" || len(resp.VideoOnlyStreams) != 0 {
			t.Fatalf("%s: live=%v type=%s hls=%q videos=%d", name, resp.IsLive, resp.StreamType, resp.HlsURL, len(resp.VideoOnlyStreams))
		}
	}
	if resp := buildStream("v", "", &youtube.Watch{Title: "over", LiveContent: true}, live); resp.IsLive || !resp.IsLiveContent {
		t.Fatal("a page that says the live is over must win over an older session")
	}
}

func TestFailedLiveSendsTheClientToHLSAtOnce(t *testing.T) {
	answer := func(kind string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		sabrFailure(w, httptest.NewRequest(http.MethodPost, "/", nil), kind)
		return w
	}
	for _, kind := range []string{sabr.FailUpstreamRefused, sabr.FailSessionChanged, sabr.FailUpstreamTimeout, sabr.FailUnknown} {
		if w := answer(liveFailure(kind)); w.Code != http.StatusUnprocessableEntity || w.Header().Get("Retry-After") != "" {
			t.Fatalf("%s answered %d, Retry-After %q", kind, w.Code, w.Header().Get("Retry-After"))
		}
	}
	if w := answer(liveFailure(sabr.FailVideoBlocked)); w.Code != http.StatusNotFound {
		t.Fatalf("a blocked live answered %d", w.Code)
	}
}
