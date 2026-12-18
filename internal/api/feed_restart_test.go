package api

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"typetype.dev/server/internal/cache"
	"typetype.dev/server/internal/youtube"
)

// TestARestartedServerShowsTheFeedWithoutAskingAgain runs against the test services (TEST_DATABASE_URL,
// TEST_DRAGONFLY_URL).
func TestARestartedServerShowsTheFeedWithoutAskingAgain(t *testing.T) {
	redis := os.Getenv("TEST_DRAGONFLY_URL")
	if redis == "" {
		t.Skip("TEST_DRAGONFLY_URL not set")
	}
	s, user, _ := accountTest(t, func(*Server, *Router) {})
	c, err := cache.Open(redis)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	s.Cache = c
	ctx := context.Background()
	const channels = 50
	for i := range channels {
		url := fmt.Sprintf("https://www.youtube.com/channel/UC%s%d", user, i)
		if _, err := s.DB.Exec(ctx, "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)", user, url); err != nil {
			t.Fatal(err)
		}
	}
	var asked atomic.Int64
	start := func() *feeds {
		f := testFeeds()
		f.s, f.queue = s, newFeedQueue(4, testPace, f.askChannel)
		f.channel = func(_ context.Context, raw, _ string) (*youtube.Channel, error) {
			asked.Add(1)
			return &youtube.Channel{Videos: []youtube.VideoItem{{ID: raw, URL: raw, Uploaded: time.Now().UnixMilli()}}}, nil
		}
		return f
	}
	if n := len(start().build(ctx, user, nil).videos); n != 2*channels || asked.Load() != 2*channels {
		t.Fatalf("first feed: %d videos after %d requests", n, asked.Load())
	}
	if n := len(start().build(ctx, user, nil).videos); n != 2*channels || asked.Load() != 2*channels {
		t.Fatalf("after a restart: %d videos after %d requests", n, asked.Load())
	}
}

func TestAnAnswerSurvivesARestart(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	raw, err := packChannel(channelVideos{ok: true, at: at, videos: []youtube.VideoItem{{ID: "over", IsLive: true}, {ID: "video", Uploaded: 5}}})
	if err != nil {
		t.Fatal(err)
	}
	cv, ok := unpackChannel(raw)
	if !ok || !cv.ok || cv.at.UnixMilli() != at.UnixMilli() || len(cv.videos) != 1 || cv.videos[0].ID != "video" || cv.videos[0].Uploaded != 5 {
		t.Fatalf("read back %+v", cv)
	}
}
