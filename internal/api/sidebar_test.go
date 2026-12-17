package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestSidebarLayoutFollowsTheAccount(t *testing.T) {
	s, user, call := accountTest(t, func(s *Server, rt *Router) { s.sidebarRoutes(rt) })
	t.Cleanup(func() { s.DB.Exec(context.Background(), "DELETE FROM sidebar_layouts WHERE user_id = $1", user) })
	if w := call("GET", "/settings/sidebar", ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"items":[]}` {
		t.Fatalf("empty layout = %d %s", w.Code, w.Body)
	}
	layout := `{"items":[{"id":"subscriptions","visible":true},{"id":"admin","visible":false},{"id":"home","visible":true}]}`
	if w := call("PUT", "/settings/sidebar", layout); w.Code != http.StatusOK {
		t.Fatalf("save = %d %s", w.Code, w.Body)
	}
	if w := call("GET", "/settings/sidebar", ""); strings.TrimSpace(w.Body.String()) != layout {
		t.Fatalf("saved layout = %s", w.Body)
	}
	for _, bad := range []string{`{}`, `{"items":[{"id":"Home","visible":true}]}`,
		`{"items":[{"id":"home","visible":true},{"id":"home","visible":false}]}`, `{"items":[{"id":"","visible":true}]}`} {
		if w := call("PUT", "/settings/sidebar", bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, w.Code)
		}
	}
}
