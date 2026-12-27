package api

import (
	"context"
	"net/http/httptest"
	"testing"

	"typetype.dev/server/internal/youtube"
)

func TestARefusedVideoNeverComesBackToTheHome(t *testing.T) {
	s, user, _ := accountTest(t, func(*Server, *Router) {})
	const refused, other = "https://www.youtube.com/watch?v=refusedvide", "https://www.youtube.com/watch?v=anothervide"
	if _, err := s.DB.Exec(context.Background(), `INSERT INTO recommender_feedback (id, user_id, kind, verdict, video_url, algorithm_id, parameters_json, created_at)
VALUES ($1 || 'r', $1, 'video', 'not_for_me', $2, 'signals', '{}', 1)`, user, refused); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	profile, _, err := (&recPools{s: s}).profile(r, user, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !profile.Disliked[refused] || profile.Disliked[other] {
		t.Errorf("left out of a new page: %v", profile.Disliked)
	}
	items, err := s.homeItems(r, user, []youtube.VideoItem{{URL: refused}, {URL: other}}, true)
	if err != nil || len(items) != 1 || items[0].URL != other {
		t.Errorf("left in a page already prepared: %+v %v", items, err)
	}
}
