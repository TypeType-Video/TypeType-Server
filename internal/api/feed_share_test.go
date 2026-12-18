package api

import (
	"context"
	"testing"
	"time"
	"unsafe"

	"typetype.dev/server/internal/youtube"
)

// TestFeedsShareTheirVideos runs against the test database (TEST_DATABASE_URL): two users following the same channels
// read the same videos, and a video two channels made names both subscriptions.
func TestFeedsShareTheirVideos(t *testing.T) {
	s, one, _ := accountTest(t, func(*Server, *Router) {})
	ctx, two := context.Background(), one+"-other"
	t.Cleanup(func() { s.DB.Exec(ctx, "DELETE FROM subscriptions WHERE user_id = $1", two) })
	const a, b = "https://www.youtube.com/channel/UCshareA", "https://www.youtube.com/channel/UCshareB"
	f := testFeeds()
	f.s = s
	answer := func(tab string, ids ...string) {
		var videos []youtube.VideoItem
		for _, id := range ids {
			videos = append(videos, youtube.VideoItem{ID: id, URL: id, Uploaded: time.Now().UnixMilli()})
		}
		settleVideos(tab, videos)
		f.channels.Store(tab, holdChannel(channelVideos{ok: true, at: time.Now(), videos: videos}))
	}
	answer(a, "alone", "both")
	answer(b, "both")
	answer(liveTab(a), "live")
	answer(liveTab(b))
	for _, user := range []string{one, two} {
		for _, u := range []string{a, b} {
			if _, err := s.DB.Exec(ctx, "INSERT INTO subscriptions (user_id, channel_url, name, avatar_url, subscribed_at) VALUES ($1, $2, 'c', '', 0)", user, u); err != nil {
				t.Fatal(err)
			}
		}
	}
	first, second := f.build(ctx, one, nil), f.build(ctx, two, nil)
	if len(first.videos) != 3 || len(second.videos) != 3 {
		t.Fatalf("%d and %d videos", len(first.videos), len(second.videos))
	}
	for i, v := range first.videos {
		if v.ID != "both" && v.VideoItem != second.videos[i].VideoItem {
			t.Errorf("%s is kept twice", v.ID)
		}
		if want := map[string]int{"alone": 1, "both": 2, "live": 1}[v.ID]; len(v.sources) != want {
			t.Errorf("%s comes from %v", v.ID, v.sources)
		}
		if v.IsLiveContent != (v.ID == "live") || v.ID != "both" && v.UploaderURL != a {
			t.Errorf("%s: live %v, channel %s", v.ID, v.IsLiveContent, v.UploaderURL)
		}
	}
}

func TestATabKeepsEachRepeatedTextOnce(t *testing.T) {
	raw, err := packChannel(channelVideos{at: time.Now(), videos: []youtube.VideoItem{
		{ID: "https://video/1", URL: "https://video/1", UploaderName: "A channel"}, {ID: "https://video/2", URL: "https://video/2", UploaderName: "A channel"}}})
	if err != nil {
		t.Fatal(err)
	}
	cv, _ := unpackChannel(raw)
	settleVideos("https://www.youtube.com/channel/UCx/streams", cv.videos)
	one, two := cv.videos[0], cv.videos[1]
	if unsafe.StringData(one.ID) != unsafe.StringData(one.URL) || unsafe.StringData(one.UploaderName) != unsafe.StringData(two.UploaderName) ||
		unsafe.StringData(one.UploaderURL) != unsafe.StringData(two.UploaderURL) {
		t.Error("a repeated text is kept twice")
	}
	if !one.IsLiveContent || one.UploaderURL != "https://www.youtube.com/channel/UCx" || two.URL != "https://video/2" {
		t.Errorf("settled as %+v", one)
	}
}
