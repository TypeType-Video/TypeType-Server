package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/youtube"
)

func neverAgainTest(t *testing.T) (*Server, string, func(string, ...any)) {
	t.Helper()
	s, user, _ := accountTest(t, func(*Server, *Router) {})
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := s.DB.Exec(context.Background(), sql, append([]any{user}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, table := range []string{"history", "disliked_videos", "recommender_feedback", "blocked_channels", "shorts_taste", "shorts_seen"} {
			s.DB.Exec(context.Background(), "DELETE FROM "+table+" WHERE user_id = $1", user)
		}
	})
	return s, user, exec
}

const watchedRow = `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, duration, progress, watched_at)
VALUES ($1 || $2, $1, $2, '', '', '', '', 100, 10, 1)`

func urlsOf(videos []youtube.VideoItem) string {
	var out []string
	for _, v := range videos {
		out = append(out, v.URL)
	}
	return strings.Join(out, " ")
}

func TestNothingWatchedRefusedOrBlockedIsProposedAgain(t *testing.T) {
	s, user, exec := neverAgainTest(t)
	for _, u := range []string{"https://youtube.com/shorts/watchedshrt", "https://youtu.be/watchedlink?t=4", "https://www.youtube.com/live/watchedlive",
		"https://www.bilibili.com/video/BV1xx411c7mD?p=2", "https://www.nicovideo.jp/watch/sm9?from=1"} {
		exec(watchedRow, u)
	}
	exec(`INSERT INTO recommender_feedback (id, user_id, kind, verdict, video_url, algorithm_id, parameters_json, created_at)
VALUES ($1 || 'r', $1, 'video', 'not_for_me', 'https://youtu.be/refusedvide', 'signals', '{}', 1)`)
	exec("INSERT INTO disliked_videos (user_id, video_url, disliked_at) VALUES ($1, 'https://www.youtube.com/watch?v=dislikedvid', 1)")
	exec("INSERT INTO blocked_channels (user_id, channel_url, blocked_at) VALUES ($1, 'https://www.youtube.com/channel/UCblocked', 1)")
	watch := func(id string) youtube.VideoItem {
		return youtube.VideoItem{URL: "https://www.youtube.com/watch?v=" + id}
	}
	blocked := watch("fromblocked")
	blocked.UploaderURL = "https://www.youtube.com/channel/UCblocked"
	videos := []youtube.VideoItem{watch("watchedshrt"), watch("watchedlink"), watch("watchedlive"), watch("refusedvide"), watch("dislikedvid"), blocked,
		{URL: "https://www.bilibili.com/video/BV1xx411c7mD"}, {URL: "https://www.nicovideo.jp/watch/sm9"}, {URL: "https://www.nicovideo.jp/watch/sm99"}, watch("anothervide")}
	r := httptest.NewRequest("GET", "/", nil)
	items, err := s.homeItems(r, user, videos, true)
	if got := urlsOf(items); err != nil || got != "https://www.nicovideo.jp/watch/sm99 https://www.youtube.com/watch?v=anothervide" {
		t.Errorf("proposed again: %q %v", got, err)
	}
	if items, _ = s.unseen(r.Context(), "guest:someone", videos[:2]); len(items) != 2 {
		t.Errorf("a guest has no history: %q", urlsOf(items))
	}
}

func TestAWatchedVideoStaysOnlyInTheRowsMadeForIt(t *testing.T) {
	s, user, exec := neverAgainTest(t)
	const started, refused, fresh = "https://www.youtube.com/watch?v=startedvide", "https://www.youtube.com/watch?v=refusedvide", "https://www.youtube.com/watch?v=anothervide"
	exec(watchedRow, started)
	exec(watchedRow, refused)
	exec("INSERT INTO disliked_videos (user_id, video_url, disliked_at) VALUES ($1, $2, 1)", refused)
	page := &recommender.HomePage{Items: []youtube.VideoItem{{URL: started}, {URL: refused}, {URL: fresh}}, Rows: []recommender.Row{
		{ID: "resume", Reason: "continue", VideoURLs: []string{started, refused}}, {ID: "again", Reason: "watch_again", VideoURLs: []string{started, refused}},
		{ID: "subject", Reason: "topic", VideoURLs: []string{fresh, started}}}}
	w := httptest.NewRecorder()
	s.writeRecommenderPage(w, httptest.NewRequest("GET", "/", nil), user, page)
	var got struct {
		Items []youtube.VideoItem
		Rows  []recommender.Row
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	rows := ""
	for _, row := range got.Rows {
		rows += row.ID + "=" + strings.Join(row.VideoURLs, ",") + " "
	}
	if want := "resume=" + started + " again=" + started + " subject=" + fresh + " "; rows != want || urlsOf(got.Items) != started+" "+fresh {
		t.Errorf("rows %q items %q", rows, urlsOf(got.Items))
	}
}

func TestNoShortIsForgottenHoweverManyWereSeen(t *testing.T) {
	s, user, _ := neverAgainTest(t)
	ctx := context.Background()
	short := func(i int) string { return fmt.Sprintf("https://www.youtube.com/shorts/short%06d", i) }
	for from := 0; from < 9000; from += 3000 {
		var played []recommend.ShortWatch
		for i := from; i < from+3000; i++ {
			played = append(played, recommend.ShortWatch{URL: short(i), Duration: 20, Watched: 20, At: 1})
		}
		if _, err := s.learnShorts(ctx, user, played, func(*recommend.ShortsTaste) {}, false, 1); err != nil {
			t.Fatal(err)
		}
	}
	left, err := s.unseen(ctx, user, []youtube.VideoItem{{URL: short(0)}, {URL: "https://www.youtube.com/watch?v=short004500"}, {URL: short(8999)}, {URL: short(9000)}})
	if got := urlsOf(left); err != nil || got != short(9000) {
		t.Errorf("proposed again: %q %v", got, err)
	}
}

func TestAVideoMarkedWatchedLeavesTheHome(t *testing.T) {
	s, user, exec := neverAgainTest(t)
	t.Cleanup(func() {
		s.DB.Exec(context.Background(), "DELETE FROM progress WHERE user_id = $1", user)
		s.DB.Exec(context.Background(), "DELETE FROM settings WHERE user_id = $1", user)
	})
	const half, marked, unplayed, fresh = "https://www.youtube.com/watch?v=halfwayvide", "https://www.youtube.com/watch?v=markedvideo",
		"https://www.youtube.com/watch?v=unplayedvid", "https://www.youtube.com/watch?v=anothervide"
	exec(watchedRow, half)
	exec(watchedRow, marked)
	exec("UPDATE history SET duration = 1000 WHERE user_id = $1")
	mark := func(url string, position int) {
		exec(`INSERT INTO progress (user_id, video_url, position, updated_at) VALUES ($1, $2, $3, 5)
ON CONFLICT (user_id, video_url) DO UPDATE SET position = EXCLUDED.position`, url, position)
	}
	mark(half, 850_000)
	mark(marked, 1_000_000)
	mark(unplayed, 1_000_000)
	home := func() string {
		page := &recommender.HomePage{BuiltAt: 3, Items: []youtube.VideoItem{{URL: half}, {URL: marked}, {URL: unplayed}, {URL: fresh}}, Rows: []recommender.Row{
			{ID: "resume", Reason: "continue", VideoURLs: []string{half, marked}}, {ID: "subject", Reason: "topic", VideoURLs: []string{unplayed, fresh}}}}
		w := httptest.NewRecorder()
		s.writeRecommenderPage(w, httptest.NewRequest("GET", "/", nil), user, page)
		var got struct {
			Items []youtube.VideoItem
			Rows  []recommender.Row
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		out := urlsOf(got.Items)
		for _, row := range got.Rows {
			out += " " + row.ID + "=" + strings.Join(row.VideoURLs, ",")
		}
		return out
	}
	if got, want := home(), half+" "+fresh+" resume="+half+" subject="+fresh; got != want {
		t.Errorf("home %q, want %q", got, want)
	}
	exec("INSERT INTO settings (user_id, watched_threshold_percent) VALUES ($1, 80) ON CONFLICT (user_id) DO UPDATE SET watched_threshold_percent = 80")
	if got, want := home(), fresh+" subject="+fresh; got != want {
		t.Errorf("the person's own threshold is ignored: home %q, want %q", got, want)
	}
	mark(unplayed, 0)
	if got, want := home(), unplayed+" "+fresh+" subject="+unplayed+","+fresh; got != want {
		t.Errorf("unmarked: home %q, want %q", got, want)
	}
}
