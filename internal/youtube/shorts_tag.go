package youtube

import (
	"context"
	"encoding/base64"
	"strings"
	"unicode"
)

// ShortsTagged is one page of the Shorts under a hashtag, without their titles, and the token of the page after it. An
// exit that YouTube turns away from its search still reads these.
func (c *Client) ShortsTagged(ctx context.Context, subject, page string) ([]VideoItem, string, error) {
	body := map[string]any{"continuation": page}
	if page == "" {
		tag := hashtag(subject)
		if tag == "" {
			return nil, "", nil
		}
		body = map[string]any{"browseId": "FEhashtag", "params": tagParams(tag)}
	}
	res, err := c.Call(ctx, Web, "browse", body)
	if err != nil {
		return nil, "", err
	}
	var cards []any
	for _, tab := range List(res, "contents", "twoColumnBrowseResultsRenderer", "tabs") {
		cards = append(cards, List(tab, "tabRenderer", "content", "richGridRenderer", "contents")...)
	}
	for _, a := range List(res, "onResponseReceivedActions") {
		cards = append(cards, List(a, "appendContinuationItemsAction", "continuationItems")...)
	}
	var out []VideoItem
	next := ""
	for _, card := range cards {
		if t := Str(card, "continuationItemRenderer", "continuationEndpoint", "continuationCommand", "token"); t != "" {
			next = t
		}
		s := Obj(card, "richItemRenderer", "content", "shortsLockupViewModel")
		v, _ := fromShortsLockup(s)
		if v.URL == "" {
			continue
		}
		if ch := reelChannel(Str(s, "onTap", "innertubeCommand", "reelWatchEndpoint", "params")); ch != "" {
			v.UploaderURL = ChannelURL(ch)
		}
		out = append(out, v)
	}
	return out, next, nil
}

// hashtag writes a subject the way people tag it: "Street food" is #streetfood.
func hashtag(subject string) string {
	tag := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || r == '_' {
			return unicode.ToLower(r)
		}
		return -1
	}, subject)
	if len(tag) > 100 {
		return ""
	}
	return tag
}

// tagParams asks for the Shorts tab of a hashtag.
func tagParams(tag string) string {
	b := append([]byte{0x0a, byte(len(tag))}, tag...)
	b = append(b, 0x18, 0x03)
	return base64.URLEncoding.EncodeToString(append([]byte{0xea, 0x05, byte(len(b))}, b...))
}
