package api

import (
	"errors"
	"testing"
	"time"

	"typetype.dev/server/internal/bilibili"
)

func TestVideosPreparedInAdvanceHaveABudget(t *testing.T) {
	var g biliGuard
	now := time.Unix(1_000_000, 0)
	for i := range previewsPerWindow {
		if !g.allowPreview(now.Add(time.Duration(i) * time.Second)) {
			t.Fatalf("preview %d refused", i)
		}
	}
	if g.allowPreview(now.Add(2 * time.Minute)) {
		t.Fatal("the budget was passed")
	}
	if !g.allowPreview(now.Add(previewWindow)) {
		t.Fatal("the budget never came back")
	}
	if g.holding(now) {
		t.Fatal("previews alone stopped the videos people open")
	}
}

func TestRefusalsInARowPauseEveryone(t *testing.T) {
	var g biliGuard
	now := time.Unix(1_000_000, 0)
	refuse := func(times int) {
		for range times {
			g.answered(bilibili.ErrRiskControl, now)
		}
	}
	refuse(refusalsBeforeHold - 1)
	g.answered(errors.New("network"), now)
	if g.holding(now) {
		t.Fatal("paused too early")
	}
	g.answered(nil, now)
	refuse(refusalsBeforeHold - 1)
	if g.holding(now) {
		t.Fatal("an answer did not clear the refusals")
	}
	refuse(1)
	if !g.holding(now) || g.allowPreview(now) {
		t.Fatal("not paused after refusals in a row")
	}
	now = now.Add(holdAfterRefusals)
	if g.holding(now) {
		t.Fatal("the pause never ended")
	}
	refuse(1)
	if !g.holding(now) {
		t.Fatal("one more refusal did not start the pause again")
	}
}
