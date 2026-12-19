package youtube

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type redirected struct{ to string }

func (r redirected) RoundTrip(req *http.Request) (*http.Response, error) {
	out, err := http.NewRequestWithContext(req.Context(), req.Method, r.to, req.Body)
	if err != nil {
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(out)
}

func TestLateAnswersAreToldFromTheOthers(t *testing.T) {
	var delay time.Duration
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(delay)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	c := NewClientWithHTTP(&http.Client{Transport: redirected{srv.URL}})
	c.vis, c.at = "v", time.Now()
	var seen []bool
	c.OnAnswered(func(late bool) { seen = append(seen, late) })

	if _, err := c.Call(t.Context(), AndroidVR, "browse", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	delay = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, _ = c.Call(ctx, AndroidVR, "browse", map[string]any{})
	left, leave := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, leave)
	_, _ = c.Call(left, AndroidVR, "browse", map[string]any{})

	if len(seen) != 2 || seen[0] || !seen[1] {
		t.Fatalf("seen %v, want one in time, one late, and nothing for the viewer who left", seen)
	}
}
