package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

func musicTest(t *testing.T) (*Server, string) {
	t.Helper()
	s, user, _ := neverAgainTest(t)
	t.Cleanup(func() {
		s.DB.Exec(context.Background(), "DELETE FROM youtube_music_facts WHERE video_id LIKE 'mus%'")
		s.DB.Exec(context.Background(), "DELETE FROM settings WHERE user_id = $1", user)
	})
	return s, user
}

func hideMusic(t *testing.T, s *Server, user string) {
	t.Helper()
	st := store.DefaultSettings()
	st.HideMusicOnHome = true
	if _, err := store.UpsertSettings(context.Background(), s.DB, user, st); err != nil {
		t.Fatal(err)
	}
	userMemos.invalidate()
}

func opened(s *Server, id, channel, category string) {
	s.videoOpened(context.Background(), &streamResponse{ID: id, UploaderURL: channel, Category: category})
}

func TestMusicIsToldByItsTitleThenTheVideoThenItsChannelThenTheBadge(t *testing.T) {
	s, _ := musicTest(t)
	const band, cook = "https://www.youtube.com/channel/UCmusband", "https://www.youtube.com/channel/UCmuscook"
	for _, id := range []string{"musband0001", "musband0002", "musband0003", "musband0004"} {
		opened(s, id, band, "Music")
	}
	opened(s, "musband0005", band, "People & Blogs")
	for _, id := range []string{"muscook0001", "muscook0002", "muscook0003"} {
		opened(s, id, cook, "Howto & Style")
	}
	opened(s, "muslonely01", "https://www.youtube.com/channel/UCmusone", "Music")
	opened(s, "musfiled001", "https://www.youtube.com/channel/UCmusfiled", "Entertainment")
	video := func(id, channel string) youtube.VideoItem {
		return youtube.VideoItem{URL: youtube.WatchURL(id), UploaderURL: channel}
	}
	artist := video("musartist01", "https://www.youtube.com/channel/UCmusnew")
	artist.UploaderArtist = true
	topic := video("mustopic001", "https://www.youtube.com/channel/UCmustopic")
	topic.UploaderName = "Some Band - Topic"
	filed := video("musfiled001", "https://www.youtube.com/channel/UCmusfiled")
	filed.Title = "Some Band - Some Song (Official Video)"
	cookWithBadge := video("muscook0009", cook)
	cookWithBadge.UploaderArtist = true
	music, err := s.musicAmong(context.Background(), []youtube.VideoItem{video("musband0001", band), video("musband0005", band), video("musband0009", band),
		video("muscook0001", cook), cookWithBadge, video("muslonely01", ""), video("muslonely02", "https://www.youtube.com/channel/UCmusone"),
		artist, topic, filed, video("musunknown1", "https://www.youtube.com/channel/UCmusnobody")})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, id := range []string{"musband0001", "musband0005", "musband0009", "muscook0001", "muscook0009", "muslonely01", "muslonely02", "musartist01",
		"mustopic001", "musfiled001", "musunknown1"} {
		if music[youtube.WatchURL(id)] {
			got = append(got, id)
		}
	}
	if want := "musband0001 musband0009 muslonely01 musartist01 mustopic001 musfiled001"; strings.Join(got, " ") != want {
		t.Errorf("music: %q, want %q", strings.Join(got, " "), want)
	}
}

func TestTheBuiltInHomeDrawsNoMusicAndLeavesItsPoolAlone(t *testing.T) {
	s, _ := musicTest(t)
	opened(s, "musclip0001", "https://www.youtube.com/channel/UCmusa", "Music")
	clip, talk := youtube.VideoItem{URL: youtube.WatchURL("musclip0001")}, youtube.VideoItem{URL: youtube.WatchURL("mustalk0001")}
	pool := recommend.Pool{Subscriptions: []recommend.Video{clip, talk}, Discovery: []recommend.Video{talk, clip, talk}}
	quiet, err := s.withoutMusic(context.Background(), pool)
	if err != nil || len(quiet.Subscriptions) != 1 || len(quiet.Discovery) != 2 {
		t.Fatalf("left %d and %d, %v", len(quiet.Subscriptions), len(quiet.Discovery), err)
	}
	if len(pool.Subscriptions) != 2 || len(pool.Discovery) != 3 || pool.Discovery[1].URL != clip.URL {
		t.Errorf("the shared pool changed: %q %q", urlsOf(pool.Subscriptions), urlsOf(pool.Discovery))
	}
}

func TestHiddenMusicLeavesTheRecommenderPageButNotTheRowsThatResumeIt(t *testing.T) {
	s, user := musicTest(t)
	const clip, started, talk = "https://www.youtube.com/watch?v=musclip0001", "https://www.youtube.com/watch?v=musclip0002", "https://www.youtube.com/watch?v=mustalk0001"
	opened(s, "musclip0001", "", "Music")
	opened(s, "musclip0002", "", "Music")
	page := func() string {
		w := httptest.NewRecorder()
		s.writeRecommenderPage(w, httptest.NewRequest("GET", "/", nil), user, &recommender.HomePage{
			Items: []youtube.VideoItem{{URL: started}, {URL: clip}, {URL: talk}}, Rows: []recommender.Row{
				{ID: "resume", Reason: "continue", VideoURLs: []string{started}}, {ID: "again", Reason: "watch_again", VideoURLs: []string{clip}},
				{ID: "subject", Reason: "topic", VideoURLs: []string{clip, talk, started}}}})
		var got struct {
			Items []youtube.VideoItem
			Rows  []recommender.Row
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		out := urlsOf(got.Items) + " |"
		for _, row := range got.Rows {
			out += " " + row.ID + "=" + strings.Join(row.VideoURLs, ",")
		}
		return strings.ReplaceAll(out, "https://www.youtube.com/watch?v=", "")
	}
	if got, want := page(), "musclip0002 musclip0001 mustalk0001 | resume=musclip0002 again=musclip0001 subject=musclip0001,mustalk0001,musclip0002"; got != want {
		t.Errorf("without the setting the page changed: %q", got)
	}
	hideMusic(t, s, user)
	if got, want := page(), "musclip0002 musclip0001 mustalk0001 | resume=musclip0002 again=musclip0001 subject=mustalk0001"; got != want {
		t.Errorf("with the setting: %q, want %q", got, want)
	}
}

func TestATitleSaysMusicUnlessItOnlyTalksAboutIt(t *testing.T) {
	titled := func(title string) bool { return titledAsMusic(youtube.VideoItem{Title: title}) }
	for _, title := range []string{"Gojira - Stranded [OFFICIAL VIDEO]", "Blok3 - KUSURA BAKMA (Lyrics/Sözleri)", "Phil Collins Greatest Hits Full Album 2025",
		"Katy Perry - I Kissed a Girl (guitar cover)", "Relaxing Sleep Music + Insomnia", "Chansons d'amour françaises", "Afro Mix 2026",
		"Lang Lang - Rachmaninoff Piano Concerto No.2", "Calm Your Soul - Indie/Folk Playlist", "Dua Lipa: Tiny Desk (Home) Concert",
		"The Greatest Showman - Never Enough (Vídeo con letra)", "Zero8 | Les Misérables Medley"} {
		if !titled(title) {
			t.Errorf("not told as music: %q", title)
		}
	}
	for _, title := range []string{"OUTSTATION – DILHAARA (Official Music Video) FIRST TIME REACTION", "Why Does Music Only Use 12 Different Notes?",
		"MUSIC THEORY for guitar", "The History of the Guitar Solo (Full Documentary)", "Feel Good Inc. by Gorillaz | Just Dance: Decades of Hits - Full Gameplay",
		"How to bake bread", "I Restored This Yellowed & Broken SNES"} {
		if titled(title) {
			t.Errorf("told as music: %q", title)
		}
	}
	named := func(title, channel string) bool {
		return titledAsMusic(youtube.VideoItem{Title: title, UploaderName: channel})
	}
	if !named("Victony - AMAZON", "Victony") || !named("@Victony – Amazon", "victony ") {
		t.Error("a song on its artist's channel is not told as music")
	}
	if named("Victony - AMAZON", "Somebody Else") || named("The Art of Listening - Music Documentary (2021)", "The Art Of Listening") ||
		named("Victony at home", "Victony") || named(" - a title", "") {
		t.Error("a channel name told music where there is none")
	}
}

func TestTheBuiltInPoolIsCutAfterItsMusicLeft(t *testing.T) {
	s, user := musicTest(t)
	s.Cache, s.recs = testCacheServer(t).Cache, newRecPools(s)
	ctx := context.Background()
	opened(s, "musclip0001", "https://www.youtube.com/channel/UCmusa", "Music")
	clip, talk := youtube.WatchURL("musclip0001"), youtube.WatchURL("mustalk0001")
	starts := []recommend.Watched{{URL: clip}, {URL: talk}}
	if left := s.recs.startsWithoutMusic(ctx, starts); len(left) != 1 || left[0].URL != talk || starts[0].URL != clip {
		t.Errorf("starts left: %v of %v", left, starts)
	}
	pr := &recommend.Profile{Seen: map[string]bool{}}
	s.recs.markMusic(ctx, pr, []youtube.VideoItem{{URL: clip}, {URL: talk}})
	if !pr.Seen[recommend.SeenKey(clip)] || pr.Seen[recommend.SeenKey(talk)] {
		t.Errorf("dropped before the cut: %v", pr.Seen)
	}
	key := poolKey(user, 0, false)
	s.recs.store(ctx, key, recPoolOf(4), time.Minute)
	s.recs.renewHome(ctx, user)
	_, fresh := s.recs.read(ctx, key)
	if _, old := s.recs.read(ctx, key+":stale"); fresh || !old {
		t.Errorf("after the setting changed: fresh %v, old one still served %v", fresh, old)
	}
}
