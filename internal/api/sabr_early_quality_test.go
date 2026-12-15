package api

import (
	"net/http/httptest"
	"testing"
)

func TestTheBootstrapTakesTheQualityThePageAsks(t *testing.T) {
	for raw, want := range map[string]int{"720": 720, "1080p": 1080, "": 0, "auto": 0, "-1": 0} {
		h, ok := askedQuality(httptest.NewRequest("GET", "/streams/youtube/sabr/bootstrap?quality="+raw, nil))
		if h != want && ok || ok != (want > 0) {
			t.Fatalf("quality %q read as %d, %v", raw, h, ok)
		}
	}
}
