package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestLayoutsFollowTheAccount(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) { s.layoutRoutes(rt) })
	t.Cleanup(func() { s.DB.Exec(context.Background(), "DELETE FROM ui_layouts WHERE user_id = $1", user) })
	if w := call("GET", "/settings/layouts/sidebar", ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"items":[]}` {
		t.Fatalf("empty layout = %d %s", w.Code, w.Body)
	}
	layout := `{"items":[{"id":"subscriptions","visible":true},{"id":"admin","visible":false},{"id":"home","visible":true}]}`
	if w := call("PUT", "/settings/layouts/sidebar", layout); w.Code != http.StatusOK {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	if w := call("GET", "/settings/layouts/sidebar", ""); strings.TrimSpace(w.Body.String()) != layout {
		t.Fatalf("saved layout = %s", w.Body)
	}
	for _, bad := range []string{`{}`, `{"items":[{"id":"Home","visible":true}]}`,
		`{"items":[{"id":"home","visible":true},{"id":"home","visible":false}]}`, `{"items":[{"id":"","visible":true}]}`} {
		if w := call("PUT", "/settings/layouts/sidebar", bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, w.Code)
		}
	}
	if w := call("GET", "/settings/layouts/library", ""); strings.TrimSpace(w.Body.String()) != `{"items":[]}` {
		t.Fatalf("library layout = %s", w.Body)
	}
	if w := call("PUT", "/settings/layouts/player", layout); w.Code != http.StatusNotFound {
		t.Fatalf("unknown layout = %d", w.Code)
	}
}
