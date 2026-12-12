package youtube

import (
	"context"
	"net/http"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func exitAnswering(status int, calls *int) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		*calls++
		return &http.Response{StatusCode: status, Body: http.NoBody, Request: r}, nil
	})}
}

func TestRefusedNextLeavesThroughTheFallback(t *testing.T) {
	var egress, fallback int
	c := &Client{http: exitAnswering(http.StatusForbidden, &egress), fallback: exitAnswering(http.StatusOK, &fallback)}
	ask := func(endpoint string) int {
		res, err := c.send(context.Background(), Web, endpoint, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	if got := ask("next"); got != http.StatusOK || egress != 1 || fallback != 1 {
		t.Fatalf("status %d after %d egress and %d fallback calls", got, egress, fallback)
	}
	if ask("next"); egress != 1 || fallback != 2 {
		t.Fatalf("the refused egress was asked again: %d egress, %d fallback", egress, fallback)
	}
	if got := ask("search"); got != http.StatusForbidden || fallback != 2 {
		t.Fatalf("search answered %d through the fallback", got)
	}
	c.nextHeld.Store(time.Now().Add(-time.Second).UnixMilli())
	if ask("next"); egress != 3 {
		t.Fatalf("the egress got no second chance: %d calls", egress)
	}
}

func TestNextKeepsToTheEgressWithoutAFallback(t *testing.T) {
	var egress int
	c := &Client{http: exitAnswering(http.StatusForbidden, &egress)}
	c.SetNextFallback("")
	res, err := c.send(context.Background(), Web, "next", nil, "")
	if err != nil || res.StatusCode != http.StatusForbidden || egress != 1 {
		t.Fatalf("got %v, %v after %d calls", res, err, egress)
	}
}
