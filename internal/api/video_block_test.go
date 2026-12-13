package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"typetype.dev/server/internal/sabr"
	"typetype.dev/server/internal/youtube"
)

// webPlayer answers every YouTube request with the playabilityStatus given, except the video that plays, and counts
// the player calls.
type webPlayer struct {
	status string
	plays  string
	calls  atomic.Int32
}

func (p *webPlayer) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/player") {
		p.calls.Add(1)
	}
	status := p.status
	if r.Body != nil && p.plays != "" {
		if asked, _ := io.ReadAll(r.Body); strings.Contains(string(asked), p.plays) {
			status = `{"status":"OK"}`
		}
	}
	body, _ := json.Marshal(map[string]any{"playabilityStatus": json.RawMessage(status)})
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(body))), Request: r}, nil
}

func blockServer(web *webPlayer) *Server {
	return &Server{YT: youtube.NewClientWithHTTP(&http.Client{Transport: web}), blocks: newBlocks()}
}

func refused(status, reason string) error {
	return &sabr.TokenError{HTTP: 500, Refusal: &sabr.Refusal{Status: status, Reason: reason}}
}

func TestAgeRestrictedVideoIsBlockedWithoutAskingTheWebPlayer(t *testing.T) {
	web := &webPlayer{status: `{"status":"OK"}`}
	s := blockServer(web)

	rs := s.videoBlock(context.Background(), "age", refused("LOGIN_REQUIRED", "Sign in to confirm your age"))

	if rs == nil || rs.Code != "age_restricted" || web.calls.Load() != 0 {
		t.Fatalf("got %+v after %d web calls, want age_restricted and none", rs, web.calls.Load())
	}
}

func TestUnavailableOnMwebButPlayableOnTheWebIsNoBlock(t *testing.T) {
	web := &webPlayer{status: `{"status":"OK"}`}
	s := blockServer(web)

	if rs := s.videoBlock(context.Background(), "v1", refused("UNPLAYABLE", "Video unavailable")); rs != nil {
		t.Fatalf("got %+v, want no block: the session is refused, not the video", rs)
	}
	s.videoBlock(context.Background(), "v1", refused("UNPLAYABLE", "Video unavailable"))
	if n := web.calls.Load(); n != 1 {
		t.Fatalf("asked the web player %d times, want once within the verdict's lifetime", n)
	}
}

func TestUnavailableEverywhereIsBlocked(t *testing.T) {
	s := blockServer(&webPlayer{status: `{"status":"ERROR","reason":"Video unavailable"}`})

	rs := s.videoBlock(context.Background(), "gone", refused("UNPLAYABLE", "Video unavailable"))

	if rs == nil || rs.Code != "content_unavailable" {
		t.Fatalf("got %+v, want content_unavailable", rs)
	}
}

func TestBotCheckIsNeverTheVideo(t *testing.T) {
	web := &webPlayer{status: `{"status":"OK"}`}
	s := blockServer(web)

	rs := s.videoBlock(context.Background(), "v2", refused("LOGIN_REQUIRED", "Sign in to confirm you're not a bot"))
	if rs != nil {
		t.Fatalf("got %+v, want no block", rs)
	}
	if rs := s.videoBlock(context.Background(), "v3", context.DeadlineExceeded); rs != nil {
		t.Fatalf("got %+v for an error that is no refusal", rs)
	}
}

func TestBlockedAnswerCarriesTheYoutubeLinkAndLoginOffer(t *testing.T) {
	s := blockServer(&webPlayer{})
	w := httptest.NewRecorder()

	s.writeBlocked(w, httptest.NewRequest("GET", "/", nil), "abc", &youtube.Restriction{Code: "age_restricted", Message: "m"})

	var body blockedBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusForbidden || body.Code != "age_restricted" || body.Restriction != "age_restricted" ||
		body.YoutubeURL != "https://www.youtube.com/watch?v=abc" || body.YoutubeLoginAvailable {
		t.Fatalf("got %d %+v", w.Code, body)
	}
}
