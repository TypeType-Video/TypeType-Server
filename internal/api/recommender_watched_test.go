package api

import (
	"strings"
	"testing"

	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/youtube"
)

func TestWatchedVideosLeaveAPageBuiltBefore(t *testing.T) {
	items := []youtube.VideoItem{{URL: "new"}, {URL: "done"}, {URL: "half"}, {URL: "seen"}}
	rows := []recommender.Row{{Reason: "continue", VideoURLs: []string{"done", "half"}}, {Reason: "topic", VideoURLs: []string{"new", "half", "seen"}}}
	kept, left := withoutWatched(items, rows, map[string]bool{"done": true}, map[string]bool{"half": true, "seen": true})
	var urls []string
	for _, v := range kept {
		urls = append(urls, v.URL)
	}
	if got := strings.Join(urls, " "); got != "new half" {
		t.Errorf("items %q", got)
	}
	if got := strings.Join(left[0].VideoURLs, " ") + "|" + strings.Join(left[1].VideoURLs, " "); got != "half|new" {
		t.Errorf("rows %q", got)
	}
	if len(rows[0].VideoURLs) != 2 {
		t.Error("the kept page was changed")
	}
}
