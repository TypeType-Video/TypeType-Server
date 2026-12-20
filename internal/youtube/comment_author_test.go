package youtube

import (
	"testing"
	"time"
)

func TestCommentKeepsItsAuthorWithoutADisplayName(t *testing.T) {
	for _, c := range []struct{ shown, path, want string }{
		{"@someone", "/@someone", "@someone"},
		{"", "/root", "root"},
		{"", "/c/Some%20Name", "Some Name"},
		{"", "/@handle", "@handle"},
		{"", "/channel/UCx", ""},
		{"", "", ""},
	} {
		entities := map[string]map[string]any{"k": {"commentEntityPayload": map[string]any{
			"properties": map[string]any{"commentId": "id"},
			"author": map[string]any{"displayName": c.shown, "channelCommand": map[string]any{"innertubeCommand": map[string]any{
				"browseEndpoint": map[string]any{"canonicalBaseUrl": c.path}}}},
		}}}
		got, ok := commentFrom(map[string]any{"commentKey": "k"}, entities, time.Now())
		if !ok || got.Author != c.want {
			t.Errorf("%q %q: %q, want %q", c.shown, c.path, got.Author, c.want)
		}
	}
}
