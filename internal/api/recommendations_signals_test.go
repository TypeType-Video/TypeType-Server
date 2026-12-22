package api

import (
	"context"
	"net/http/httptest"
	"testing"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

func TestHomeStartsFromTheHistoryOfItsService(t *testing.T) {
	s, user, _ := accountTest(t, func(*Server, *Router) {})
	ctx := context.Background()
	add := func(id, url string, at int64) {
		if _, err := s.DB.Exec(ctx, `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, channel_avatar, duration, progress, watched_at)
VALUES ($1 || $2, $2, $3, 'title', '', '', 'channel', '', 600, 0, $4)`, id, user, url, at); err != nil {
			t.Fatal(err)
		}
	}
	const recent, short, bili = "https://www.youtube.com/watch?v=recentvideo", "https://www.youtube.com/shorts/watchedshrt", "https://www.bilibili.com/video/BV1xx411c7mD"
	add("a", recent, 30)
	add("b", bili, 20)
	add("c", short, 10)
	if _, err := s.DB.Exec(ctx, "INSERT INTO progress (user_id, video_url, position, updated_at) VALUES ($1, $2, 90000, 1)", user, recent); err != nil {
		t.Fatal(err)
	}
	p := &recPools{s: s}
	profile, sig, err := p.profile(httptest.NewRequest("GET", "/", nil), user, 0)
	if err != nil || len(sig.history) != 3 || sig.history[0].URL != recent || sig.history[0].Position != 90 {
		t.Fatalf("history %+v %v", sig, err)
	}
	if !profile.Seen[recommend.SeenKey("https://youtu.be/recentvideo")] {
		t.Error("a watched video must be known whatever its address")
	}
	if _, sig, err = p.profile(httptest.NewRequest("GET", "/", nil), user, 5); err != nil || len(sig.history) != 1 || sig.history[0].URL != bili {
		t.Fatalf("Bilibili history %+v %v", sig, err)
	}
	fresh := &recommend.Profile{Seen: map[string]bool{}}
	p.markWatched(ctx, fresh, user, []youtube.VideoItem{{URL: "https://www.youtube.com/watch?v=watchedshrt"}, {URL: "https://www.youtube.com/watch?v=neverbefore"}})
	if len(fresh.Seen) != 1 || !fresh.Seen["watchedshrt"] {
		t.Fatalf("watched among the proposed: %v", fresh.Seen)
	}
}
