package youtube

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxCards is how many videos one unnamed playlist takes.
const maxCards = 50

var (
	errNoList     = errors.New("YouTube made no list of these videos")
	errNoSequence = errors.New("YouTube started no Shorts")
	// ErrTired is YouTube answering nothing to an exit that asked too much, where it would redirect even unknown videos.
	ErrTired = errors.New("YouTube wants fewer requests")
)

// reelParams asks for what follows a Short, with nothing about who watches.
func reelParams(id string) string {
	b := append([]byte{0x0a, byte(len(id))}, id...)
	b = append(b, 0x2a, 0x02, 0x18, 0x05, 0x50, 0x19, 0x68, 0x00)
	return url.QueryEscape(base64.StdEncoding.EncodeToString(b))
}

// ShortsAfter names the Shorts YouTube plays after one, without its ads: eight or so, and other ones each time. About a
// third stay on its subject; the rest is what it shows to anyone. Only the first page is worth asking: the next ones
// weigh 2 MB.
func (c *Client) ShortsAfter(ctx context.Context, id string) ([]string, error) {
	return c.reelSequence(ctx, reelParams(id), id)
}

// ShortsForAnyone names the Shorts YouTube starts a new visitor with, without a subject nor a search.
func (c *Client) ShortsForAnyone(ctx context.Context) ([]string, error) {
	res, err := c.Call(ctx, Web, "reel/reel_item_watch", map[string]any{"inputType": "REEL_WATCH_INPUT_TYPE_SEEDLESS", "params": "CA8%3D"})
	if err != nil {
		return nil, err
	}
	first := Str(res, "replacementEndpoint", "reelWatchEndpoint", "videoId")
	next := Str(res, "sequenceContinuation")
	if next == "" {
		return nil, errNoSequence
	}
	out, err := c.reelSequence(ctx, next, first)
	if first != "" {
		out = append([]string{first}, out...)
	}
	return out, err
}

func (c *Client) reelSequence(ctx context.Context, params, id string) ([]string, error) {
	res, err := c.Call(ctx, Web, "reel/reel_watch_sequence", map[string]any{"sequenceParams": params})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range List(res, "entries") {
		reel := Obj(e, "command", "reelWatchEndpoint")
		if next := Str(reel, "videoId"); next != "" && next != id && Obj(reel, "adClientParams") == nil {
			out = append(out, next)
		}
	}
	return out, nil
}

// ShortCards completes Shorts known by their ID alone, maxCards at most, in two requests: the sequence of a Short gives
// neither title nor channel, and an unnamed playlist gives both.
func (c *Client) ShortCards(ctx context.Context, ids []string) ([]VideoItem, error) {
	ids = ids[:min(len(ids), maxCards)]
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := c.unnamedList(ctx, ids)
	if err != nil {
		return nil, err
	}
	res, err := c.call(ctx, Web, "next", map[string]any{"playlistId": list}, nextSkip)
	if err != nil {
		return nil, err
	}
	asked := map[string]bool{}
	for _, id := range ids {
		asked[id] = true
	}
	var out []VideoItem
	now := time.Now()
	for _, it := range List(res, "contents", "twoColumnWatchNextResults", "playlist", "playlist", "contents") {
		v, ok := FromVideoRenderer(Obj(it, "playlistPanelVideoRenderer"), now)
		id := strings.TrimPrefix(v.URL, WatchURL(""))
		if !ok || !asked[id] || v.Title == "" || v.UploaderURL == "" {
			continue
		}
		delete(asked, id)
		v.IsShortFormContent = true
		out = append(out, v)
	}
	return out, nil
}

// unnamedList has YouTube make a playlist of videos, which it names in a redirection.
func (c *Client) unnamedList(ctx context.Context, ids []string) (string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodHead, "https://www.youtube.com/watch_videos?video_ids="+strings.Join(ids, ","), nil)
	req.Header.Set("User-Agent", Web.UA)
	req.Header.Set("Cookie", "SOCS=CAI")
	hc := *c.http
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := hc.Do(req)
	if err != nil {
		c.noteAnswer(err)
		return "", err
	}
	res.Body.Close()
	c.noteStatus(res.StatusCode)
	if res.StatusCode/100 != 3 {
		return "", fmt.Errorf("%w: status %d for a list", ErrTired, res.StatusCode)
	}
	to, err := url.Parse(res.Header.Get("Location"))
	if err != nil || to.Query().Get("list") == "" {
		return "", errNoList
	}
	return to.Query().Get("list"), nil
}
