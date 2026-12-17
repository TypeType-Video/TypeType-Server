package api

import (
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"typetype.dev/server/internal/httpx"
)

const layoutMaxItems = 40

var layoutItemID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// layoutNames are the lists a viewer can arrange: the web sidebar and the app Library sections.
var layoutNames = map[string]bool{"sidebar": true, "library": true}

// layoutItem is one entry of a list in the order the viewer chose. The server keeps the ids it is sent; each client
// knows which entries exist and adds the ones a layout does not name yet.
type layoutItem struct {
	ID      string `json:"id"`
	Visible bool   `json:"visible"`
}

type layout struct {
	Items []layoutItem `json:"items"`
}

func (s *Server) layoutRoutes(rt *Router) {
	rt.Handle("GET", "/settings/layouts/{name}", s.authed(s.getLayout))
	rt.Handle("PUT", "/settings/layouts/{name}", s.authed(s.putLayout))
}

func (s *Server) getLayout(w http.ResponseWriter, r *http.Request, user string) {
	name := r.PathValue("name")
	if !layoutNames[name] {
		plain(w, r, http.StatusNotFound, "Unknown layout")
		return
	}
	out := layout{Items: []layoutItem{}}
	err := s.DB.QueryRow(r.Context(), "SELECT items FROM ui_layouts WHERE user_id = $1 AND name = $2", user, name).Scan(&out.Items)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

func (s *Server) putLayout(w http.ResponseWriter, r *http.Request, user string) {
	name := r.PathValue("name")
	if !layoutNames[name] {
		plain(w, r, http.StatusNotFound, "Unknown layout")
		return
	}
	var in layout
	if !decodeOr(w, r, &in, "Invalid request body") {
		return
	}
	if in.Items == nil || len(in.Items) > layoutMaxItems {
		plain(w, r, http.StatusBadRequest, "Invalid request body")
		return
	}
	seen := map[string]bool{}
	for _, it := range in.Items {
		if !layoutItemID.MatchString(it.ID) || seen[it.ID] {
			plain(w, r, http.StatusBadRequest, "Invalid request body")
			return
		}
		seen[it.ID] = true
	}
	_, err := s.DB.Exec(r.Context(), `INSERT INTO ui_layouts (user_id, name, items, updated_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, name) DO UPDATE SET items = EXCLUDED.items, updated_at = EXCLUDED.updated_at`, user, name, in.Items, time.Now().UnixMilli())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, in)
}
