package youtube

import (
	"testing"
	"time"
)

func TestARefusedPlayerTakesTheDateOfThePage(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ date, ago, want string }{
		{"Nov 10, 2014", "12 iminyaka edlule", "2014-11-10"},
		{"Dis 3, 2025", "", "2025-12-03"},
		{"Streamed live on Aug 2, 2026", "4 months ago", "2026-08-02"},
		{"Dec 18, 2026", "5 hours ago", "2026-12-18T07:00:00Z"},
		{"Xyz 10, 2014", "12 years ago", "2014"},
		{"Premieres Dec 24, 2026", "", ""},
		{"", "", ""},
	} {
		w := &Watch{ID: "v", Uploaded: -1}
		parseNext(w, nextWithDate(c.date, c.ago), now)
		if c.want == "" {
			if w.Uploaded != -1 || w.UploadDate != "" {
				t.Errorf("%q: got %s", c.date, w.UploadDate)
			}
			continue
		}
		got := time.UnixMilli(w.Uploaded).UTC().Format(time.RFC3339)
		if got[:len(c.want)] != c.want || w.UploadDate != got {
			t.Errorf("%q, %q: got %s and %s, want %s", c.date, c.ago, got, w.UploadDate, c.want)
		}
	}
}

func TestThePlayerDateStaysFirst(t *testing.T) {
	w := &Watch{ID: "v", UploadDate: "2014-11-10T06:05:55-08:00", Uploaded: 1415628355000}
	parseNext(w, nextWithDate("Nov 11, 2014", ""), time.Now())
	if w.Uploaded != 1415628355000 || w.UploadDate != "2014-11-10T06:05:55-08:00" {
		t.Fatalf("got %s", w.UploadDate)
	}
}

func nextWithDate(date, ago string) map[string]any {
	primary := map[string]any{"dateText": map[string]any{"simpleText": date}, "relativeDateText": map[string]any{"simpleText": ago}}
	contents := []any{map[string]any{"videoPrimaryInfoRenderer": primary}}
	results := map[string]any{"results": map[string]any{"contents": contents}}
	return map[string]any{"contents": map[string]any{"twoColumnWatchNextResults": map[string]any{"results": results}}}
}
