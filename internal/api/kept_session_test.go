package api

import (
	"context"
	"net/http"
	"testing"

	"typetype.dev/server/internal/youtube"
)

const signIn = `{"status":"LOGIN_REQUIRED","reason":"Please sign in"}`

func TestARefusedVideoIsBlockedOnceTheSessionWasKept(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}}}
	web := &webPlayer{status: signIn}
	s, _ := healthServer(f, web)

	if code, _ := answered(t, s, "v1", refused("LOGIN_REQUIRED", "Please sign in")); code != http.StatusServiceUnavailable {
		t.Fatalf("answered %d, want a wait while the session is checked", code)
	}
	waitIdle(t, s.acceptance)
	probes, _ := f.seen()
	asked := web.calls.Load()

	code, body := answered(t, s, "v1", refused("LOGIN_REQUIRED", "Please sign in"))
	waitIdle(t, s.acceptance)
	if code != http.StatusNotFound || body["code"] != "content_unavailable" {
		t.Fatalf("answered %d %v, want the video's own refusal", code, body)
	}
	if again, _ := f.seen(); len(again) != len(probes) || web.calls.Load() != asked {
		t.Fatalf("asked YouTube again: %v, %d web calls after %d", again, web.calls.Load(), asked)
	}
}

func TestAnotherRefusedVideoStillChecksAKeptSession(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}}}
	s, _ := healthServer(f, &webPlayer{status: signIn})

	answered(t, s, "v1", refused("LOGIN_REQUIRED", "Please sign in"))
	waitIdle(t, s.acceptance)
	before, _ := f.seen()
	code, _ := answered(t, s, "v2", refused("LOGIN_REQUIRED", "Please sign in"))
	waitIdle(t, s.acceptance)
	if after, _ := f.seen(); code != http.StatusServiceUnavailable || len(after) == len(before) {
		t.Fatalf("answered %d after %d probes then %d, want another check", code, len(before), len(after))
	}
}

func TestAReplacedSessionLeavesNoVerdict(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{}, {"bbb@120000": true}}}
	s, _ := healthServer(f, &webPlayer{status: signIn})

	answered(t, s, "v1", refused("LOGIN_REQUIRED", "Please sign in"))
	waitIdle(t, s.acceptance)
	if v, known := s.blocks.get("v1"); known {
		t.Fatalf("remembered %v from the session replaced", v)
	}
	if s.exitRefuses(context.Background(), "v1", &youtube.Restriction{Code: "age_restricted"}) {
		t.Fatal("an age restriction was blamed on the exit")
	}
}
