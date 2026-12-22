package api

import (
	"testing"

	"typetype.dev/server/internal/youtube"
)

// The page of a search is shared for a few seconds between everyone who asks for it.
func TestTheFilterOfOnePersonLeavesTheSharedSearchAlone(t *testing.T) {
	shared := youtube.SearchPage{
		Items:    []youtube.VideoItem{{ID: "one"}, {ID: "two"}, {ID: "three"}},
		Channels: []youtube.ChannelResult{{URL: "https://www.youtube.com/channel/a"}, {URL: "https://www.youtube.com/channel/b"}},
	}
	mine := shared
	restrictSearch(&mine, func(v youtube.VideoItem) bool { return v.ID == "one" }, &accessProfile{})
	for i, id := range []string{"one", "two", "three"} {
		if shared.Items[i].ID != id {
			t.Fatalf("place %d of the shared page became %s", i, shared.Items[i].ID)
		}
	}
	if shared.Channels[0].URL != "https://www.youtube.com/channel/a" || shared.Channels[1].URL != "https://www.youtube.com/channel/b" {
		t.Fatalf("shared channels: %+v", shared.Channels)
	}
}
