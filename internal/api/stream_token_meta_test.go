package api

import (
	"testing"

	"typetype.dev/server/internal/sabr"
	"typetype.dev/server/internal/youtube"
)

func TestARestrictedPageTakesItsChannelFromTheToken(t *testing.T) {
	in := &sabr.Info{Title: "Video", Meta: sabr.Meta{Author: "Token", ChannelID: "UCx", ChannelAvatar: "https://i/a.jpg", ViewCount: 12,
		ThumbnailURL: "https://i/t.jpg", Description: "About", Tags: []string{"a"}}}
	got := buildStream("v", "", &youtube.Watch{}, in)
	if got.Title != "Video" || got.UploaderName != "Token" || got.UploaderURL != "https://www.youtube.com/channel/UCx" ||
		got.UploaderAvatarURL != "https://i/a.jpg" || got.ViewCount != 12 || got.ThumbnailURL != "https://i/t.jpg" ||
		got.Description != "About" || len(got.Tags) != 1 {
		t.Fatalf("restricted page %+v", got)
	}
	got = buildStream("v", "", &youtube.Watch{UploaderName: "Page", ViewCount: 99, Description: "Full", Tags: []string{"b", "c"}}, in)
	if got.UploaderName != "Page" || got.ViewCount != 99 || got.Description != "Full" || len(got.Tags) != 2 {
		t.Fatalf("the watch page comes first: %+v", got)
	}
}
