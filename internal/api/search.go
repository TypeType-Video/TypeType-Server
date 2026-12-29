package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/youtube"
)

// serviceParam reads ?service= like the Kotlin routes: missing or not a number is one error, unknown another.
func serviceParam(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(r.URL.Query().Get("service"))
	if err != nil {
		plain(w, r, http.StatusBadRequest, "Missing or invalid 'service' parameter")
		return 0, false
	}
	if id != 0 && id != 5 && id != 6 {
		plain(w, r, http.StatusBadRequest, "Invalid 'service' parameter")
		return 0, false
	}
	return id, true
}

func (s *Server) searchRoutes(rt *Router) {
	rt.Handle("GET", "/search", s.zones.extraction.Limit(nil, func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.publicAccess(w, r)
		if !ok {
			return
		}
		q := r.URL.Query().Get("q")
		if !r.URL.Query().Has("q") {
			plain(w, r, http.StatusBadRequest, "Missing 'q' parameter")
			return
		}
		if p, isPlugin := s.pluginService(w, r); isPlugin {
			if p != nil {
				s.writePluginSearch(w, r, user, p, q)
			}
			return
		}
		svc, ok := serviceParam(w, r)
		if !ok {
			return
		}
		tree := filtersFor(svc)
		if tree == nil {
			notWritten(w, r)
			return
		}
		sel, ok := selectFilters(w, r, tree)
		if !ok {
			return
		}
		next := r.URL.Query().Get("nextpage")
		page, f := s.cachedSearch(r.Context(), svc, q, sel, next)
		if f != nil {
			if f.bad {
				plain(w, r, f.Status, f.Message)
			} else {
				httpx.Error(w, r, f.Status, f.Message, f.Code)
			}
			return
		}
		s.filterSearchPage(r, user, &page)
		if sel.contentGiven {
			// Without one, Bilibili's default is videos, and the channel its aggregated search adds stays.
			kindFilter(&page, sel.content.name)
		}
		httpx.JSON(w, http.StatusOK, page)
	}))
	rt.Handle("GET", "/search/filters", s.searchFilters)
	rt.Handle("GET", "/suggestions", s.zones.extraction.Limit(nil, func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.publicAccess(w, r); !ok {
			return
		}
		if !r.URL.Query().Has("query") {
			plain(w, r, http.StatusBadRequest, "Missing 'query' parameter")
			return
		}
		if p, isPlugin := s.pluginService(w, r); isPlugin {
			if p != nil {
				httpx.JSON(w, http.StatusOK, []string{})
			}
			return
		}
		svc, ok := serviceParam(w, r)
		if !ok {
			return
		}
		out, fail := s.cachedSuggestions(r.Context(), svc, r.URL.Query().Get("query"))
		if fail != nil {
			httpx.Error(w, r, http.StatusUnprocessableEntity, "Suggestions failed", "error")
			return
		}
		httpx.JSON(w, http.StatusOK, out)
	}))
	rt.Handle("GET", "/trending", s.zones.extraction.Limit(nil, func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.publicAccess(w, r)
		if !ok {
			return
		}
		if p, isPlugin := s.pluginService(w, r); isPlugin {
			if p != nil {
				s.writePluginTrending(w, r, user, p)
			}
			return
		}
		svc, ok := serviceParam(w, r)
		if !ok {
			return
		}
		if svc != 0 && svc != 5 && svc != 6 {
			notWritten(w, r)
			return
		}
		out, fail := s.trending(r.Context(), svc)
		if fail != nil {
			httpx.Error(w, r, http.StatusUnprocessableEntity, "Trending failed", "error")
			return
		}
		hidden, err := s.listFilter(r, user)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if out, err = s.unseen(r.Context(), user, out); err != nil {
			s.fail(w, r, err)
			return
		}
		shown := []youtube.VideoItem{}
		for _, v := range s.accessFor(r.Context(), user).filter(out) {
			if !hidden(v) {
				shown = append(shown, v)
			}
		}
		httpx.JSON(w, http.StatusOK, shown)
	}))
}

// cachedSearch is CachedSearchService: ten minutes for a first page, five for the next ones, one for a list of lives,
// an empty first page kept 30 s at most.
func (s *Server) cachedSearch(ctx context.Context, svc int, q string, sel searchSelection, next string) (youtube.SearchPage, *extractFail) {
	ttl := int64(600)
	switch {
	case svc != 0 && sel.content.name == "lives":
		ttl = 60
	case next != "":
		ttl = 300
	}
	area := cacheArea[youtube.SearchPage]{name: "search", admit: func(p youtube.SearchPage) admission {
		return firstPageAdmission(next, len(p.Items) == 0 && len(p.Playlists) == 0 && len(p.Channels) == 0, ttl)
	}}
	return publicCached(s, ctx, area, searchKey(svc, q, sel, next), func(ctx context.Context) (youtube.SearchPage, *extractFail) {
		page, err := s.search(ctx, svc, q, sel, next)
		switch {
		case errors.Is(err, youtube.ErrBadPage):
			return page, &extractFail{Status: http.StatusBadRequest, Message: "Invalid page", bad: true}
		case err != nil:
			s.Log.Warn("search", "service", svc, "err", err)
			return page, &extractFail{Status: http.StatusUnprocessableEntity, Message: "Search failed", Code: "error", cut: errors.Is(err, youtube.ErrCut)}
		}
		return page, nil
	})
}

func searchKey(svc int, q string, sel searchSelection, next string) string {
	parts := []string{strconv.Itoa(svc), q, next, sel.content.name}
	switch svc {
	case 0:
		var sorts []string
		for _, it := range sel.sorts {
			sorts = append(sorts, it.name)
		}
		slices.Sort(sorts)
		parts = append(parts, sorts...)
	case 5:
		// Without a content filter, the first page also carries the best channel.
		parts = append(parts, sel.extra(), strconv.FormatBool(sel.contentGiven))
	case 6:
		parts = append(parts, sel.niconicoQuery())
	}
	return publicCacheKey("search-v4", parts...)
}

func (s *Server) search(ctx context.Context, svc int, q string, sel searchSelection, next string) (youtube.SearchPage, error) {
	switch {
	case svc == 5:
		return s.bilibiliSearch(ctx, q, sel, next)
	case svc == 6:
		return s.niconicoSearch(ctx, q, sel, next)
	case sel.content.field == ytMusic || strings.HasPrefix(next, "ytm1."):
		return s.YT.MusicSearch(ctx, q, sel.content.name, sel.content.music, next)
	}
	return s.YT.Search(ctx, q, youtubeSP(sel.content, sel.sorts), next)
}

// cachedSuggestions is CachedSuggestionService: half an hour for YouTube, a quarter of an hour for Bilibili and
// NicoNico, an empty list not kept.
func (s *Server) cachedSuggestions(ctx context.Context, svc int, q string) ([]string, *extractFail) {
	ttl := int64(1800)
	if svc != 0 {
		ttl = 900
	}
	area := cacheArea[[]string]{name: "suggestions", admit: func(l []string) admission { return firstPageAdmission("", len(l) == 0, ttl) }}
	return publicCached(s, ctx, area, publicCacheKey("suggestions", strconv.Itoa(svc), q), func(ctx context.Context) ([]string, *extractFail) {
		var out []string
		var err error
		switch svc {
		case 5:
			out, err = s.bili.Suggestions(ctx, q)
		case 6:
			out, err = s.nico.Suggestions(ctx, q)
		default:
			out, err = s.YT.Suggestions(ctx, q)
		}
		if err != nil {
			s.Log.Warn("suggestions", "service", svc, "err", err)
			return nil, &extractFail{Status: http.StatusUnprocessableEntity, Message: "Suggestions failed", Code: "error", cut: errors.Is(err, youtube.ErrCut)}
		}
		return out, nil
	})
}

// filterSearchPage drops what the user blocked and what their access rules do not allow.
func (s *Server) filterSearchPage(r *http.Request, user string, page *youtube.SearchPage) {
	var blocked func(youtube.VideoItem) bool
	if user != "" {
		blocked, _ = s.listFilter(r, user)
	}
	restrictSearch(page, blocked, s.accessFor(r.Context(), user))
}

// restrictSearch copies what it keeps: the page may come from the shared public cache.
func restrictSearch(page *youtube.SearchPage, blocked func(youtube.VideoItem) bool, access *accessProfile) {
	if blocked != nil {
		kept := make([]youtube.VideoItem, 0, len(page.Items))
		for _, v := range page.Items {
			if !blocked(v) {
				kept = append(kept, v)
			}
		}
		page.Items = kept
	}
	if access != nil {
		page.Items = access.filter(page.Items)
		kept := make([]youtube.ChannelResult, 0, len(page.Channels))
		for _, c := range page.Channels {
			if access.allowsChannel(c.URL, c.Name) {
				kept = append(kept, c)
			}
		}
		page.Channels = kept
	}
}
