package recommender

import (
	"context"
	"testing"

	"typetype.dev/server/internal/youtube"
)

func TestOnlyAPersonWhoHidesMusicHasItMarked(t *testing.T) {
	if hidesMusic(snapshotBody(PageRequest{}, 1, "", nil, nil, nil, nil)) {
		t.Fatal("music hidden without the choice")
	}
	if !hidesMusic(snapshotBody(PageRequest{Settings: Settings{HideMusic: true}}, 1, "", nil, nil, nil, nil)) {
		t.Fatal("the choice does not reach the recommender")
	}
	if (Settings{HideMusic: true}).pageKey() == (Settings{}).pageKey() {
		t.Error("both choices share their pages")
	}
	clip, talk := youtube.VideoItem{URL: "https://www.youtube.com/watch?v=clip"}, youtube.VideoItem{URL: "https://www.youtube.com/watch?v=talk"}
	c := Candidates{Groups: []any{map[string]any{"source": map[string]any{"kind": "trending"}, "videos": []any{Candidate(clip), Candidate(talk)}}},
		VideosByURL: map[string]youtube.VideoItem{clip.URL: clip, talk.URL: talk}}
	sources := &Sources{load: Loaders{Music: func(context.Context, []youtube.VideoItem) map[string]bool { return map[string]bool{clip.URL: true} }}}
	sources.MarkMusic(context.Background(), c)
	videos := c.Groups[0].(map[string]any)["videos"].([]any)
	if videos[0].(map[string]any)["music"] != true || videos[1].(map[string]any)["music"] != nil {
		t.Errorf("marked %v", videos)
	}
}

func TestTheWatchedMusicIsToldToTheRecommender(t *testing.T) {
	watches := []HistoryItem{{ID: "1", URL: "https://www.youtube.com/watch?v=song", Title: "A song"}, {ID: "2", URL: "https://www.youtube.com/watch?v=talk"}}
	h := &History{Music: func(_ context.Context, videos []youtube.VideoItem) map[string]bool {
		return map[string]bool{videos[0].URL: videos[0].Title == "A song"}
	}}
	h.markMusic(context.Background(), watches)
	sent := HistoryUpload("k", watches, nil, nil, 0, true)["history"].([]any)
	if sent[0].(map[string]any)["music"] != true || sent[1].(map[string]any)["music"] != nil {
		t.Errorf("sent %v", sent)
	}
}
