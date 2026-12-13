package api

import (
	"testing"

	"typetype.dev/server/internal/youtube"
)

func TestAFadedVideoStillPlaysWithinTheArchiveWindow(t *testing.T) {
	const now = 400 * dayMs
	const channel = "https://www.youtube.com/channel/UCfun"
	profile := func(days int) *focusProfile {
		return &focusProfile{seed: "user", entertainment: map[string]bool{channelKey(channel): true}, strict: true,
			archiveDays: days, archiveCutoff: now - int64(days)*dayMs}
	}
	published := func(age float64) *int64 {
		at := now - int64(age*float64(dayMs))
		return &at
	}
	recent := youtube.VideoItem{URL: "https://www.youtube.com/watch?v=recent00000", UploaderURL: channel, PublishedAt: published(2)}
	p := profile(7)
	if p.keepsFeedVideo(recent) {
		t.Fatal("a fully faded channel must leave the feeds")
	}
	if b := p.playbackBlock(channel, recent.PublishedAt); b != nil {
		t.Fatalf("a listed video must play, got %v", b)
	}

	for _, c := range []struct {
		days  int
		age   float64
		plays bool
	}{
		{7, 6.9, true}, {7, 7.9, true}, {7, 8.1, false},
		{15, 18, true}, {15, 21, false},
		{30, 45, true}, {30, 60, false},
		{365, 366, true}, {7, 380, false},
	} {
		b := profile(c.days).playbackBlock(channel, published(c.age))
		if (b == nil) != c.plays {
			t.Errorf("window %d days, video %.1f days old: plays = %v", c.days, c.age, b == nil)
		}
		if b != nil && b["code"] != "focus_entertainment_blocked" {
			t.Errorf("code = %v", b["code"])
		}
	}
}
