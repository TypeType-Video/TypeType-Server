package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/youtube"
)

func (s *Server) channelRoutes(rt *Router) {
	rt.Handle("GET", "/channel", s.zones.channel.Limit(nil, func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("url")
		if raw == "" {
			plain(w, r, http.StatusBadRequest, "Missing 'url' parameter")
			return
		}
		s.channelPage(w, r, raw, r.URL.Query().Get("nextpage"), r.URL.Query().Get("sort"))
	}))
	rt.Handle("POST", "/channel/page", s.zones.channel.Limit(nil, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			URL      string `json:"url"`
			NextPage string `json:"nextpage"`
			Sort     string `json:"sort"`
		}
		if !decodeOr(w, r, &req, "Invalid request body") {
			return
		}
		if strings.TrimSpace(req.URL) == "" {
			plain(w, r, http.StatusBadRequest, "Missing 'url' parameter")
			return
		}
		s.channelPage(w, r, req.URL, req.NextPage, req.Sort)
	}))
	rt.Handle("GET", "/channel/posts", s.zones.channel.Limit(nil, s.channelPosts))
	rt.Handle("GET", "/channel/playlists", s.zones.channel.Limit(nil, func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("url")
		if raw == "" {
			plain(w, r, http.StatusBadRequest, "Missing 'url' parameter")
			return
		}
		if _, ok := s.publicAccess(w, r); !ok {
			return
		}
		tab := r.URL.Query().Get("tab")
		if tab == "" {
			tab = "playlists"
		}
		if tab != "playlists" && tab != "courses" {
			plain(w, r, http.StatusBadRequest, "Invalid 'tab' parameter")
			return
		}
		out, err := s.YT.ChannelPlaylists(r.Context(), raw, tab, r.URL.Query().Get("nextpage"))
		if errors.Is(err, youtube.ErrNotChannel) || errors.Is(err, youtube.ErrBadPage) {
			plain(w, r, http.StatusBadRequest, "Invalid channel URL")
			return
		}
		if err != nil {
			httpx.Error(w, r, http.StatusUnprocessableEntity, "Could not load this channel", "error")
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	}))
}

func (s *Server) channelPage(w http.ResponseWriter, r *http.Request, raw, page, sort string) {
	{
		user, ok := s.publicAccess(w, r)
		if !ok {
			return
		}
		if p := s.plugins.ForURL(raw); p != nil {
			ch, err := s.pluginChannel(r.Context(), p, raw, page)
			if err != nil {
				pluginError(w, r, err)
				return
			}
			s.writeChannel(w, r, user, ch, raw, sort)
			return
		}
		if bilibiliSpace(raw) || niconicoSpace(raw) {
			// Any other order is the one of the newest videos.
			if sort != "popular" {
				sort = "latest"
			}
		} else if sort, ok = youtubeChannelSort(raw, sort); !ok {
			plain(w, r, http.StatusBadRequest, "Invalid 'sort' parameter")
			return
		}
		ch, f := s.cachedChannel(r.Context(), raw, page, sort)
		switch {
		case f != nil && f.bad:
			plain(w, r, f.Status, f.Message)
			return
		case f != nil:
			httpx.Error(w, r, f.Status, f.Message, f.Code)
			return
		}
		s.writeChannel(w, r, user, ch, raw, sort)
	}
}

// writeChannel works on a copy: the channel may come from the shared public cache.
func (s *Server) writeChannel(w http.ResponseWriter, r *http.Request, user string, cached *youtube.Channel, raw, sort string) {
	ch := *cached
	if user != "" {
		if blocked, err := s.listFilter(r, user); err == nil {
			kept := make([]youtube.VideoItem, 0, len(ch.Videos))
			for _, v := range ch.Videos {
				if !blocked(v) {
					kept = append(kept, v)
				}
			}
			ch.Videos = kept
		}
		ch = s.focusFor(r.Context(), user).limitChannel(ch, raw, newestFirst(sort) && !channelSearch(raw))
	}
	httpx.JSON(w, http.StatusOK, ch)
}

// channelTTL is PublicCachePolicy.channelTtl.
func channelTTL(raw, next, sort string) int64 {
	l := strings.ToLower(raw)
	switch {
	case channelSearch(raw):
		return 600
	case strings.Contains(l, "/streams"), strings.Contains(l, "/livestreams"):
		return 300
	case next != "":
		return 1800
	case strings.Contains(l, "/shorts"):
		return 900
	case strings.EqualFold(sort, "latest"):
		return 900
	}
	return 3600
}

func channelSearch(raw string) bool { return strings.Contains(strings.ToLower(raw), "/search") }

// youtubeChannelSort is the order a YouTube channel page is read in. Only the videos tab has one: the other tabs and the
// search keep YouTube's own order, whatever the page was sorted by before.
func youtubeChannelSort(raw, sort string) (string, bool) {
	sort = strings.ToLower(strings.TrimSpace(sort))
	if sort != "" && !youtube.ValidChannelSort(sort) {
		return "", false
	}
	if optionalChannelTab(raw) {
		return "", true
	}
	return sort, true
}

func bilibiliSpace(raw string) bool {
	return strings.Contains(strings.ToLower(raw), "space.bilibili.com/")
}

func niconicoSpace(raw string) bool { return strings.Contains(strings.ToLower(raw), "nicovideo.jp/") }

func (s *Server) loadChannel(ctx context.Context, raw, page, sort string) (*youtube.Channel, *extractFail, error) {
	switch {
	case bilibiliSpace(raw):
		ch, err := s.bilibiliChannel(ctx, raw, page, sort)
		return ch, nil, err
	case niconicoSpace(raw):
		ch, err := s.niconicoChannel(ctx, raw, page)
		return ch, nil, err
	}
	return s.youtubeChannel(ctx, raw, page, sort)
}

// youtubeChannel asks YouTube for a page. A further page carries its order in its token, and the first page of another
// order takes the channel's header from the latest videos, most often cached already.
func (s *Server) youtubeChannel(ctx context.Context, raw, page, sort string) (*youtube.Channel, *extractFail, error) {
	if page != "" || newestFirst(sort) {
		ch, err := s.YT.Channel(ctx, raw, page)
		return ch, nil, err
	}
	header, f := s.cachedChannel(ctx, raw, "", "latest")
	if f != nil {
		return nil, f, nil
	}
	ch, err := s.YT.SortedChannel(ctx, raw, sort, header)
	return ch, nil, err
}

func optionalChannelTab(raw string) bool {
	l := strings.ToLower(raw)
	return strings.Contains(l, "/shorts") || strings.Contains(l, "/streams") || strings.Contains(l, "/livestreams") || channelSearch(raw)
}

// cachedChannel is CachedChannelService: a channel page without a name, or a video tab without videos, is
// suspect; the first page keeps its last good answer for a day.
func (s *Server) cachedChannel(ctx context.Context, raw, page, sort string) (*youtube.Channel, *extractFail) {
	ttl := channelTTL(raw, page, sort)
	area := cacheArea[*youtube.Channel]{name: "channel", keepLastGood: page == "", admit: func(ch *youtube.Channel) admission {
		switch {
		case page != "":
			return valid(ttl)
		case ch.Name == "", len(ch.Videos) == 0 && !optionalChannelTab(raw):
			return suspect
		}
		return valid(ttl)
	}}
	return publicCached(s, ctx, area, publicCacheKey("channel", raw, page, sort), func(ctx context.Context) (*youtube.Channel, *extractFail) {
		ch, f, err := s.loadChannel(ctx, raw, page, sort)
		switch {
		case f != nil:
			return nil, f
		case errors.Is(err, youtube.ErrNotChannel), errors.Is(err, youtube.ErrBadPage):
			return nil, &extractFail{Status: http.StatusBadRequest, Message: "Invalid channel URL", bad: true}
		case err != nil:
			s.Log.Warn("channel", "url", raw, "err", err)
			return nil, &extractFail{Status: http.StatusUnprocessableEntity, Message: "Could not load this channel", Code: "error", cut: errors.Is(err, youtube.ErrCut)}
		}
		return ch, nil
	})
}
