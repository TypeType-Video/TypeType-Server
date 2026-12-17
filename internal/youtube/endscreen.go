package youtube

import (
	"regexp"
	"strconv"
	"strings"
)

// EndScreenItem is one element a creator placed on the last seconds of a video. Position and size are fractions of
// the video frame; left and top place its top left corner.
type EndScreenItem struct {
	ID           string  `json:"id"`
	Type         string  `json:"type"`
	Title        string  `json:"title"`
	URL          string  `json:"url"`
	ThumbnailURL string  `json:"thumbnailUrl"`
	StartMs      int64   `json:"startMs"`
	EndMs        int64   `json:"endMs"`
	Left         float64 `json:"left"`
	Top          float64 `json:"top"`
	Width        float64 `json:"width"`
	AspectRatio  float64 `json:"aspectRatio"`
}

var (
	endScreenTypes = map[string]bool{"VIDEO": true, "PLAYLIST": true, "CHANNEL": true, "WEBSITE": true}
	clickParam     = regexp.MustCompile(`([?&])pp=[^&]*&?`)
)

// parseEndScreen reads the endscreen of a WEB player response and keeps the elements a client can place and open:
// a known type, an https destination, a timing and a size inside the frame.
func parseEndScreen(p map[string]any) []EndScreenItem {
	var out []EndScreenItem
	for _, it := range List(p, "endscreen", "endscreenRenderer", "elements") {
		e := Obj(it, "endscreenElementRenderer")
		start, err1 := strconv.ParseInt(Str(e, "startMs"), 10, 64)
		end, err2 := strconv.ParseInt(Str(e, "endMs"), 10, 64)
		left, _ := Num(e, "left")
		top, _ := Num(e, "top")
		width, _ := Num(e, "width")
		ratio, _ := Num(e, "aspectRatio")
		u := endScreenURL(Obj(e, "endpoint"))
		style := Str(e, "style")
		placed := err1 == nil && err2 == nil && start >= 0 && end > start && left >= 0 && left <= 1 && top >= 0 && top <= 1 &&
			width > 0 && width <= 1 && ratio > 0
		if !placed || !endScreenTypes[style] || !strings.HasPrefix(u, "https://") {
			continue
		}
		out = append(out, EndScreenItem{ID: Str(e, "id"), Type: strings.ToLower(style), Title: Text(e["title"]), URL: u,
			ThumbnailURL: FixURL(LastURL(List(e, "image", "thumbnails"))), StartMs: start, EndMs: end,
			Left: left, Top: top, Width: width, AspectRatio: ratio})
	}
	return out
}

// endScreenURL drops the "pp" parameter, which only tells YouTube which end screen was clicked, and unwraps the
// redirect of an external link.
func endScreenURL(ep map[string]any) string {
	if Obj(ep, "urlEndpoint") != nil {
		if u := LinkURL(ep); u != "" {
			return u
		}
	}
	u := Str(ep, "commandMetadata", "webCommandMetadata", "url")
	if u == "" {
		u = LinkURL(ep)
	}
	u = strings.TrimRight(clickParam.ReplaceAllString(u, "$1"), "?&")
	if strings.HasPrefix(u, "/") {
		return "https://www.youtube.com" + u
	}
	return u
}
