package api

import (
	"context"
	"slices"
	"testing"
	"time"

	"typetype.dev/server/internal/config"
)

func TestOnlyTheFirstAcceptedCandidateIsPromoted(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{}, {}, {}, {"bbb@120000": true}, {"bbb@120000": true}}}
	a := testAcceptance(f, "bbb")
	a.tries = 6

	a.recover("sabr_attestation_pending", "bbb", refusedAt{})

	if f.built != 3 || !slices.Equal(f.promoted, []string{"c3"}) {
		t.Fatalf("built %d candidates and promoted %v, want three built and c3 alone", f.built, f.promoted)
	}
}

func TestDueRenewalKeepsTheSessionInUseWhenNoCandidatePasses(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}, {}}}
	a := testAcceptance(f, "bbb")
	a.tries = 3

	a.renewDue("bbb")
	waitIdle(t, a)

	if f.built != 3 || len(f.promoted) != 0 {
		t.Fatalf("built %d, promoted %v; want three candidates checked and none promoted", f.built, f.promoted)
	}
	if time.Now().UnixMilli() >= a.dueUntil.Load() || a.restUntil.Load() != 0 {
		t.Fatal("a failed renewal must wait before the next one, and leave recoveries from refusals free")
	}
	a.renewDue("bbb")
	waitIdle(t, a)
	if f.built != 3 {
		t.Fatalf("a renewal started during the rest: %d candidates", f.built)
	}
}

func TestDueRenewalPromotesAnAcceptedCandidateAndMarksItChecked(t *testing.T) {
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}, {"bbb@120000": true}}}
	a := testAcceptance(f, "bbb")

	a.renewDue("bbb")
	waitIdle(t, a)

	if !slices.Equal(f.promoted, []string{"c1"}) || a.checked != "c1" {
		t.Fatalf("promoted %v, checked %q; want c1 promoted and not checked again", f.promoted, a.checked)
	}
}

func TestNewExitIsJudgedByCandidatesMintedOnIt(t *testing.T) {
	t.Setenv("YOUTUBE_EGRESS_GLUETUN_URL", "http://gluetun:8000")
	t.Setenv("YOUTUBE_EGRESS_GLUETUN_API_KEY", "k")
	f := &fakeChecks{verdicts: []map[string]bool{{"bbb@120000": true}, {}, {}, {"bbb@120000": true}}}
	a := testAcceptance(f, "bbb")
	a.s.acceptance, a.s.Cfg = a, &config.Config{}
	e := newEgressRotation(a.s)

	if e.accept(t.Context(), "bbb") != exitAccepted {
		t.Fatal("the new exit was refused although its third candidate passed")
	}
	if f.built != 3 || !slices.Equal(f.promoted, []string{"c3"}) {
		t.Fatalf("built %d candidates and promoted %v, want c3 promoted after three", f.built, f.promoted)
	}
}

func TestExitIsLeftOnceItsPlayerRefusesANewSession(t *testing.T) {
	for _, c := range []struct {
		player   error
		canLeave bool
		verdict  exitVerdict
		built    int
	}{
		{refused("LOGIN_REQUIRED", "Sign in to confirm you're not a bot"), true, exitDead, 1},
		{refused("LOGIN_REQUIRED", "Sign in to confirm you're not a bot"), false, exitOnHold, 4},
		{nil, true, exitOnHold, 4},
	} {
		f := &fakeChecks{verdicts: []map[string]bool{{}}}
		s, _ := healthServer(f, &webPlayer{})
		s.acceptance.player = func(context.Context, string, string) error { return c.player }
		if v := s.acceptance.hunt(t.Context(), "test", "bbb", refusedAt{}, 4, c.canLeave); v != c.verdict || f.built != c.built {
			t.Errorf("player %v, canLeave %v: verdict %d after %d sessions, want %d after %d", c.player, c.canLeave, v, f.built, c.verdict, c.built)
		}
	}
}
