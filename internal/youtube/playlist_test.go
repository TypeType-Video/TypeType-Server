package youtube

import (
	"encoding/json"
	"testing"
)

func TestPlaylistPagesFollowTheContinuationViewModel(t *testing.T) {
	more := func(token string) map[string]any {
		return map[string]any{"continuationItemViewModel": map[string]any{"continuationCommand": map[string]any{
			"innertubeCommand": map[string]any{"continuationCommand": map[string]any{"token": token}},
		}}}
	}
	page := map[string]any{"contents": map[string]any{"twoColumnBrowseResultsRenderer": map[string]any{"tabs": []any{
		map[string]any{"tabRenderer": map[string]any{"content": map[string]any{"sectionListRenderer": map[string]any{
			"contents": []any{
				map[string]any{"itemSectionRenderer": map[string]any{"contents": []any{
					map[string]any{"lockupViewModel": map[string]any{}},
					more("videos"),
				}}},
				more("section"),
			},
		}}}},
	}}}}
	var tokens []string
	for _, it := range playlistItems(page) {
		if tok := continuationToken(it); tok != "" {
			tokens = append(tokens, tok)
		}
	}
	if got, _ := json.Marshal(tokens); string(got) != `["videos"]` {
		t.Fatalf("tokens = %s", got)
	}
}

func TestPlaylistPagesStillReadTheContinuationRenderer(t *testing.T) {
	it := map[string]any{"continuationItemRenderer": map[string]any{"continuationEndpoint": map[string]any{
		"continuationCommand": map[string]any{"token": "old"},
	}}}
	if got := continuationToken(it); got != "old" {
		t.Fatalf("token = %q", got)
	}
}
