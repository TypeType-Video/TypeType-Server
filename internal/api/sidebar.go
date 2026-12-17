package api

import (
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"typetype.dev/server/internal/httpx"
)

const sidebarMaxItems = 40

var sidebarItemID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// sidebarItem is one entry of the web sidebar in the order the viewer chose. The server keeps the ids it is sent;
// the web knows which entries exist and adds the ones a layout does not name yet.
type sidebarItem struct {
	ID      string `json:"id"`
	Visible bool   `json:"visible"`
}

type sidebarLayout struct {
	Items []sidebarItem `json:"items"`
}

func (s *Server) sidebarRoutes(rt *Router) {
	rt.Handle("GET", "/settings/sidebar", s.authed(s.getSidebar))
	rt.Handle("PUT", "/settings/sidebar", s.authed(s.putSidebar))
}

func (s *Server) getSidebar(w http.ResponseWriter, r *http.Request, user string) {
	out := sidebarLayout{Items: []sidebarItem{}}
	err := s.DB.QueryRow(r.Context(), "SELECT items FROM sidebar_layouts WHERE user_id = $1", user).Scan(&out.Items)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (s *Server) putSidebar(w http.ResponseWriter, r *http.Request, user string) {
	var in sidebarLayout
	if !decodeOr(w, r, &in, "Invalid request body") {
		return
	}
	if in.Items == nil || len(in.Items) > sidebarMaxItems {
		plain(w, r, http.StatusBadRequest, "Invalid request body")
		return
	}
	seen := map[string]bool{}
	for _, it := range in.Items {
		if !sidebarItemID.MatchString(it.ID) || seen[it.ID] {
			plain(w, r, http.StatusBadRequest, "Invalid request body")
			return
		}
		seen[it.ID] = true
	}
	_, err := s.DB.Exec(r.Context(), `INSERT INTO sidebar_layouts (user_id, items, updated_at) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET items = EXCLUDED.items, updated_at = EXCLUDED.updated_at`, user, in.Items, time.Now().UnixMilli())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, in)
}
