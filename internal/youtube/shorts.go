package youtube

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/url"
	"strings"
	"time"
)

// fromShortsLockup reads the card of a Short, which never names its channel.
func fromShortsLockup(s map[string]any) (VideoItem, bool) {
	reel := Obj(s, "onTap", "innertubeCommand", "reelWatchEndpoint")
	id := Str(reel, "videoId")
	if id == "" {
		return VideoItem{}, false
	}
	it := VideoItem{ID: WatchURL(id), URL: WatchURL(id), Title: Str(s, "overlayMetadata", "primaryText", "content"), Duration: -1,
		ViewCount: -1, Uploaded: -1, StreamType: "video_stream", IsShortFormContent: true}
	sources := List(s, "thumbnailViewModel", "thumbnailViewModel", "image", "sources")
	if sources == nil {
		sources = List(s, "thumbnail", "sources")
	}
	it.ThumbnailURL = LastURL(sources)
	views := Str(s, "overlayMetadata", "secondRow", "metadataParts", 0, "text", "content")
	if views == "" {
		views = Str(s, "overlayMetadata", "secondaryText", "content")
	}
	if n, ok := MixedNumber(views); ok {
		it.ViewCount = n
	}
	return it, it.Title != ""
}

// The search filters that leave Shorts alone in the results, of any age or of this week.
const (
	onlyShorts     = "EgIQCQ%3D%3D"
	shortsThisWeek = "EgQIAxAJ"
)

// SearchShorts is one page of Shorts about a subject.
func (c *Client) SearchShorts(ctx context.Context, subject string) ([]VideoItem, error) {
	return c.searchShorts(ctx, subject, onlyShorts)
}

// ShortsThisWeek is one page of Shorts of the last seven days about a subject, empty for one subject in three.
func (c *Client) ShortsThisWeek(ctx context.Context, subject string) ([]VideoItem, error) {
	return c.searchShorts(ctx, subject, shortsThisWeek)
}

func (c *Client) searchShorts(ctx context.Context, subject, filter string) ([]VideoItem, error) {
	res, err := c.Call(ctx, Web, "search", map[string]any{"query": subject, "params": filter})
	if err != nil {
		return nil, err
	}
	var out []VideoItem
	for _, sec := range List(res, "contents", "twoColumnSearchResultsRenderer", "primaryContents", "sectionListRenderer", "contents") {
		for _, it := range List(sec, "itemSectionRenderer", "contents") {
			out = append(out, fromShelf(List(it, "gridShelfViewModel", "contents"))...)
			// Some subjects come as ordinary results that lead to the Shorts player.
			if r := Obj(it, "videoRenderer"); Obj(r, "navigationEndpoint", "reelWatchEndpoint") != nil {
				if v, ok := FromVideoRenderer(r, time.Now()); ok && v.Title != "" {
					v.IsShortFormContent = true
					out = append(out, v)
				}
			}
		}
	}
	return out, nil
}

// fromShelf reads a row of Shorts, each from its own channel.
func fromShelf(items []any) []VideoItem {
	var out []VideoItem
	for _, card := range items {
		s := Obj(card, "shortsLockupViewModel")
		v, ok := fromShortsLockup(s)
		if !ok {
			continue
		}
		if ch := reelChannel(Str(s, "onTap", "innertubeCommand", "reelWatchEndpoint", "params")); ch != "" {
			v.UploaderURL = ChannelURL(ch)
		}
		// "A title, 1.5 million views, 4 years ago - play Short"
		read := Str(s, "accessibilityText")
		if t, ok := TimeAgo(read[strings.LastIndexByte(read, ',')+1:], time.Now()); ok {
			v.Uploaded = t.UnixMilli()
		}
		out = append(out, v)
	}
	return out
}

// reelChannel is the channel ID (field 23, 24 characters) in the parameters of a Short's link.
func reelChannel(params string) string {
	if p, err := url.QueryUnescape(params); err == nil {
		params = p
	}
	b, err := base64.URLEncoding.DecodeString(params)
	if err != nil {
		return ""
	}
	i := bytes.Index(b, []byte("\xba\x01\x18UC"))
	if i < 0 || i+27 > len(b) {
		return ""
	}
	return string(b[i+3 : i+27])
}
