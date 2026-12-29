package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/db"
)

const abroad = `{"status":"UNPLAYABLE","reason":"Video unavailable","errorScreen":{"playerErrorMessageRenderer":{"subreason":{"simpleText":"The uploader has not made this video available in your country"}}}}`

func healthServer(f *fakeChecks, web *webPlayer) (*Server, *[]youtubeState) {
	s := blockServer(web)
	s.Log, s.refusals = slog.New(slog.NewTextHandler(io.Discard, nil)), newRefusals()
	s.acceptance = &acceptance{s: s, tries: 1, probe: f.probe, candidate: f.candidate, promote: f.promote, lastVideo: "bbb"}
	s.acceptance.player = func(ctx context.Context, id, _ string) error {
		if rs, err := s.YT.Playability(ctx, id); err != nil || rs == nil {
			return err
		}
		return refused("UNPLAYABLE", "Video unavailable")
	}
	var seen []youtubeState
	s.acceptance.health = newYoutubeHealth(func(state youtubeState) {
		seen = append(seen, state)
		s.blocks.clear()
	})
	return s, &seen
}

// answered holds the checks a refusal starts until its answer is written, as a real repair outlasts it.
func answered(t *testing.T, s *Server, id string, err error) (int, map[string]any) {
	t.Helper()
	written, probe := make(chan struct{}), s.acceptance.probe
	defer close(written)
	s.acceptance.probe = func(ctx context.Context, videoID string, atMs int64, candidate string) bool {
		<-written
		return probe(ctx, videoID, atMs, candidate)
	}
	w := httptest.NewRecorder()
	if !s.writeRefusal(w, httptest.NewRequest("GET", "/", nil), id, err) {
		return 0, nil
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return w.Code, body
}

func TestRefusedExitIsNotTakenForARegionalBlock(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{}, {"bbb@120000": true}}}
	s, seen := healthServer(f, &webPlayer{status: abroad})

	code, body := answered(t, s, "v1", refused("UNPLAYABLE", "Video unavailable"))
	if code != http.StatusServiceUnavailable || body["code"] != providerBlockedErr || body["recovering"] != true || body["retryAfterMs"] != 2000.0 {
		t.Fatalf("answered %d %v, want the server's trouble", code, body)
	}
	if v, known := s.blocks.get("v1"); known {
		t.Fatalf("remembered %v for a video refused by the exit", v)
	}
	waitIdle(t, s.acceptance)
	if len(*seen) != 2 || (*seen)[0] != youtubeRecovering || (*seen)[1] != youtubeOK {
		t.Fatalf("announced %v", *seen)
	}
}

func TestRegionalBlockIsToldWhenAnotherVideoPlays(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}}}
	s, seen := healthServer(f, &webPlayer{status: abroad, plays: "bbb"})

	code, body := answered(t, s, "v1", refused("UNPLAYABLE", "Video unavailable"))

	if code != http.StatusForbidden || body["code"] != "geographic_restriction" {
		t.Fatalf("answered %d %v, want the regional block", code, body)
	}
	if _, promoted := f.seen(); promoted != 0 || f.built != 0 || len(*seen) != 0 {
		t.Fatalf("a blocked video built %d sessions and announced %v", f.built, *seen)
	}
}

func TestAgeRestrictionNeedsNoProof(t *testing.T) {
	s, _ := healthServer(&fakeChecks{verdicts: []map[string]bool{{}}}, &webPlayer{status: `{}`})
	if _, body := answered(t, s, "age", refused("LOGIN_REQUIRED", "Sign in to confirm your age")); body["restriction"] != "age_restricted" {
		t.Fatalf("answered %v", body)
	}
	if s.acceptance.trouble() != youtubeOK {
		t.Fatal("an age restriction started a check")
	}
}

func TestNothingLeftToTryIsBlockedUntilASessionPasses(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{}}}
	s, _ := healthServer(f, &webPlayer{status: abroad})
	a := s.acceptance

	a.onHold("test", refusedAt{})
	waitIdle(t, a)
	code, body := answered(t, s, "v1", refused("UNPLAYABLE", "Video unavailable"))
	if code != http.StatusServiceUnavailable || body["recovering"] != false || body["retryAfterMs"] != 60000.0 {
		t.Fatalf("answered %d %v, want blocked", code, body)
	}
	a.accepted()
	if a.trouble() != youtubeOK {
		t.Fatal("still in trouble after an accepted session")
	}
}

func TestARefusedResumeTellsTheServersTroubleFirst(t *testing.T) {
	s, _ := healthServer(&fakeChecks{}, &webPlayer{})
	code := func() any {
		w := httptest.NewRecorder()
		s.refuseResume(w, httptest.NewRequest("POST", "/", nil), "v1", time.Second)
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return body["code"]
	}
	if got := code(); got != "resume_refused" {
		t.Fatalf("answered %v while YouTube plays", got)
	}
	s.acceptance.health.set(youtubeBlocked)
	if got := code(); got != providerBlockedErr {
		t.Fatalf("answered %v while the exit is refused", got)
	}
}

func TestARefusedVideoWaitsForTheRepairOnly(t *testing.T) {
	s, _ := healthServer(&fakeChecks{verdicts: []map[string]bool{{}}}, &webPlayer{status: abroad})
	a := s.acceptance
	a.health.set(youtubeRecovering)
	s.writeTrouble(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), "v1")
	if !a.waits("v1") || a.waits("v2") {
		t.Fatal("only the refused video waits")
	}
	a.accepted()
	if a.waits("v1") {
		t.Fatal("still waiting once repaired")
	}
}

func TestBotCheckStartsARepair(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{}, {"bbb@120000": true}}}
	s, _ := healthServer(f, &webPlayer{status: `{}`})
	code, body := answered(t, s, "v1", refused("LOGIN_REQUIRED", "Sign in to confirm you're not a bot"))
	if code != http.StatusServiceUnavailable || body["recovering"] != true {
		t.Fatalf("answered %d %v", code, body)
	}
	waitIdle(t, s.acceptance)
	if _, promoted := f.seen(); promoted != 1 {
		t.Fatalf("promoted %d sessions, want one", promoted)
	}
}

func TestAnExitNeverAcceptedGetsFewerCandidates(t *testing.T) {
	for _, c := range []struct {
		proven bool
		plays  string
		want   int
	}{{false, "bbb", exitCandidates}, {true, "bbb", 30}, {true, "", 1}} {
		f := &fakeChecks{verdicts: []map[string]bool{{}}}
		s, _ := healthServer(f, &webPlayer{status: abroad, plays: c.plays})
		a := s.acceptance
		a.tries = 30
		a.rotation, _ = testRotation(t, nil, nil, func(string) exitVerdict { return exitOnHold })
		a.proven.Store(c.proven)
		a.recover("test", "bbb", refusedAt{})
		if f.built != c.want {
			t.Fatalf("proven=%v plays=%q built %d candidates, want %d", c.proven, c.plays, f.built, c.want)
		}
		if a.trouble() != youtubeBlocked {
			t.Fatalf("state %s, want blocked", a.trouble())
		}
	}
}

func TestRotationStartsWithTheExitAcceptedBeforeTheRestart(t *testing.T) {
	known := map[string]bool{"a": true, "b": true, "c": true, "d": true}
	for range 10 {
		e, _ := testRotation(t, []string{"a", "b", "c", "d"}, known, func(string) exitVerdict { return exitAccepted })
		e.restore("gone")
		e.restore("c")
		if !e.rotate(context.Background(), "test", "v") || e.current != "c" {
			t.Fatalf("moved to %q, want c", e.current)
		}
	}
}

func TestYoutubeStateIsAnnounced(t *testing.T) {
	h := newNoticeHub()
	ch, hello, _ := h.subscribe()
	if !json.Valid(hello) || !strings.Contains(string(hello), `"youtube":"ok"`) {
		t.Fatalf("hello %s", hello)
	}
	h.youtubeChanged(youtubeRecovering)
	select {
	case e := <-ch:
		if e.name != "youtube" || string(e.data) != `{"state":"recovering"}` {
			t.Fatalf("event %s %s", e.name, e.data)
		}
	case <-time.After(time.Second):
		t.Fatal("no event")
	}
	if !strings.Contains(string(h.hello()), `"youtube":"recovering"`) {
		t.Fatalf("hello %s", h.hello())
	}
}

func TestAnExitThatRefusesANewSessionIsLeftAtOnce(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{}}}
	s, _ := healthServer(f, &webPlayer{status: abroad})
	s.acceptance.rotation, _ = testRotation(t, []string{"a"}, map[string]bool{"a": true}, func(string) exitVerdict { return exitAccepted })

	s.acceptance.onHold("test", refusedAt{})
	waitIdle(t, s.acceptance)

	if f.built != 1 || s.acceptance.rotation.current != "a" || s.acceptance.trouble() != youtubeOK {
		t.Fatalf("built %d candidates, exit %q, state %s", f.built, s.acceptance.rotation.current, s.acceptance.trouble())
	}
}

func TestExitMemorySurvivesARestart(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	t.Cleanup(func() { pool.Exec(ctx, "DELETE FROM youtube_exit") })
	for _, want := range [][2]string{{"v1", "a"}, {"v2", "b"}} {
		if err := (&exitMemory{db: pool}).save(ctx, want[0], want[1]); err != nil {
			t.Fatal(err)
		}
		if video, exit := (&exitMemory{db: pool}).load(ctx); video != want[0] || exit != want[1] {
			t.Fatalf("loaded %q %q, want %v", video, exit, want)
		}
	}
}

const provesNoBot = `{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm you’re not a bot"}`

func TestAnExitIsJudgedByItsSessionsAndNotWithoutOne(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{}, {}, {"bbb@120000": true}}}
	s, seen := healthServer(f, &webPlayer{status: provesNoBot})
	a := s.acceptance
	a.tries = 5
	a.player = func(context.Context, string, string) error { return nil }
	var g *fakeGluetun
	a.rotation, g = testRotation(t, nil, nil, func(string) exitVerdict { return exitOnHold })

	a.onHold("test", refusedAt{})
	waitIdle(t, a)

	if f.built != 2 || len(g.calls) != 0 || a.trouble() != youtubeOK {
		t.Fatalf("built %d sessions, moved %v, state %v: the exit works, only its first sessions were refused", f.built, g.calls, *seen)
	}
}

func TestAGoneVideoIsToldAlthoughTheWebPlayerWantsAProof(t *testing.T) {
	for _, c := range []struct {
		other error
		want  bool
	}{{nil, true}, {refused("UNPLAYABLE", "Video unavailable"), false}} {
		s, _ := healthServer(&fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}}}, &webPlayer{status: provesNoBot})
		s.acceptance.player = func(context.Context, string, string) error { return c.other }
		rs := s.videoBlock(t.Context(), "gone", refused("UNPLAYABLE", "Video unavailable"))
		if (rs != nil) != c.want {
			t.Errorf("another video answers %v: got %+v, want blocked %v", c.other, rs, c.want)
		}
		waitIdle(t, s.acceptance)
	}
}
