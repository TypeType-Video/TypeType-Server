package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/recommend"
)

// Apps from before the Shorts reported what is played ask for pages, one after the other. The server remembers what it
// gave them for the time of a visit, so no page repeats another one.
const (
	pagedVisit  = 3 * time.Hour
	pagedPrefix = "s."
	pagedMost   = 1000
)

func (s *Server) pagedShorts(w http.ResponseWriter, r *http.Request, user string) {
	q := r.URL.Query()
	req := shortsRequest{Limit: 20}
	if q.Has("service") {
		n, err := strconv.Atoi(q.Get("service"))
		if err != nil || n != 0 && n != 5 && n != 6 {
			plain(w, r, http.StatusBadRequest, "Invalid 'service' parameter")
			return
		}
		req.Service = n
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil {
		req.Limit = max(1, min(n, shortsPageMost))
	}
	cursor := q.Get("cursor")
	visit, ours := strings.CutPrefix(cursor, pagedPrefix)
	if _, err := strconv.ParseInt(visit, 36, 64); err != nil || !ours {
		if _, ok := recommend.DecodeCursor(cursor); !ok {
			plain(w, r, http.StatusBadRequest, "Invalid 'cursor' parameter")
			return
		}
		visit = strconv.FormatInt(recommend.NewSeed(), 36)
	}
	key := "shorts:paged:" + user + ":" + visit
	var given []string
	if raw, ok, err := s.Cache.Get(r.Context(), key); err == nil && ok {
		unpack(raw, &given)
	}
	req.given = given
	page, err := s.pickNext(r, user, req)
	if err != nil {
		s.failShorts(w, r, err)
		return
	}
	for _, v := range page.items {
		given = append(given, v.URL)
	}
	if raw, err := pack(last(given, pagedMost)); err == nil {
		s.Cache.Set(r.Context(), key, raw, pagedVisit)
	}
	var next *string
	if page.more {
		c := pagedPrefix + visit
		next = &c
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": page.items, "nextCursor": next, "hasMore": page.more, "debug": nil,
		"algorithm": nil, "rows": nil, "preparing": nil})
}
