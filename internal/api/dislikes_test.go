package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"typetype.dev/server/internal/portability"
)

func TestAVideoIsLikedOrDislikedNeverBoth(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) {
		s.dislikeRoutes(rt)
		s.mediaListRoutes(rt)
		s.backupRoutes(rt)
	})
	ctx := context.Background()
	const a, b = "https://example.org/a", "https://example.org/b"
	tap := func(method, list, video string, want int) {
		if w := call(method, "/"+list+"/"+url.PathEscape(video), ""); w.Code != want {
			t.Fatalf("%s %s: %d %s", method, list, w.Code, w.Body)
		}
	}
	state := func() string {
		var disliked []dislikedItem
		json.Unmarshal(call("GET", "/dislikes", "").Body.Bytes(), &disliked)
		liked, err := s.stringSet(ctx, "SELECT video_url FROM favorites WHERE user_id = $1", user)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for u := range liked {
			out += "+" + u[len(u)-1:]
		}
		for _, v := range disliked {
			out += "-" + v.VideoURL[len(v.VideoURL)-1:]
		}
		return out
	}
	expect := func(when, want string) {
		t.Helper()
		if got := state(); got != want {
			t.Fatalf("%s: %q, want %q", when, got, want)
		}
	}
	tap("POST", "favorites", a, http.StatusCreated)
	tap("POST", "dislikes", b, http.StatusCreated)
	expect("one of each", "+a-b")
	tap("POST", "dislikes", a, http.StatusCreated)
	expect("a like turned into a dislike", "-a-b")
	tap("POST", "favorites", b, http.StatusCreated)
	expect("a dislike turned into a like", "+b-a")
	if _, err := s.DB.Exec(ctx, `INSERT INTO history (id, user_id, url, title, thumbnail, channel_name, channel_url, channel_avatar, duration, progress, watched_at)
VALUES ($1, $1, $2, 't', '', '', 'bad channel', 'x', 100, 40, 1)`, user, a); err != nil {
		t.Fatal(err)
	}
	s.DB.Exec(ctx, "UPDATE favorites SET channel_url = 'good channel' WHERE user_id = $1", user)
	taste, _, err := (&recPools{s: s}).profile(httptest.NewRequest("GET", "/", nil), user, 0)
	if err != nil || !taste.Disliked[a] || taste.ChannelTaste["bad channel"] != -1 || taste.ChannelTaste["good channel"] != 1 {
		t.Fatalf("what the home page learns: %+v %v", taste, err)
	}
	unseen := "https://www.youtube.com/watch?v=unseen"
	tap("POST", "dislikes", unseen, http.StatusCreated)
	sent := s.recDislikes(ctx, user)
	if len(sent) != 2 || sent[0].VideoURL != unseen || sent[0].ChannelURL != "" || sent[1].VideoURL != a ||
		sent[1].Title != "t" || sent[1].ChannelURL != "bad channel" || sent[1].At == 0 {
		t.Fatalf("what the recommender learns: %+v", sent)
	}
	tap("DELETE", "dislikes", unseen, http.StatusNoContent)

	favorites := []portability.Category{portability.Favorites}
	archive, err := portability.CreateSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Delete()
	if err := (portabilityPort{s}).Export(ctx, user, favorites, archive); err != nil {
		t.Fatal(err)
	}
	var backup backupFile
	if err := json.Unmarshal(call("GET", "/backup/typetype?categories=favorites", "").Body.Bytes(), &backup); err != nil {
		t.Fatal(err)
	}
	forget := func() {
		tap("DELETE", "favorites", b, http.StatusNoContent)
		tap("DELETE", "dislikes", a, http.StatusNoContent)
		expect("nothing left", "")
	}
	forget()
	if _, err := s.restoreBackup(ctx, user, &backup, map[string]bool{"favorites": true}); err != nil {
		t.Fatal(err)
	}
	expect("after a restore", "+b-a")
	forget()
	none := func(portability.Category, int64) error { return nil }
	if n, err := (portabilityPort{s}).Import(ctx, user, archive, portability.ImportRequest{Categories: favorites, DuplicatePolicy: "keep"}, none, none); err != nil || n["favorites"] != 2 {
		t.Fatalf("import: %v %v", n, err)
	}
	expect("after an import", "+b-a")
	backup.Dislikes = nil
	if _, err := s.restoreBackup(ctx, user, &backup, map[string]bool{"favorites": true}); err != nil {
		t.Fatal(err)
	}
	expect("an older backup has no dislikes and leaves them", "+b-a")
}
