package youtube

import (
	"testing"
	"time"
)

func TestAPastLiveCardIsLiveContent(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	for text, want := range map[string]bool{
		"Kusakazwe ezinsukwini ezingu-4 ezedlule.": true,
		"Streamed 2 weeks ago":                     true,
		"ezinsukwini ezingu-4 ezedlule.":           false,
		"3 days ago":                               false,
	} {
		var it VideoItem
		setDates(&it, text, now)
		if it.IsLiveContent != want || it.IsLive {
			t.Errorf("%q: isLiveContent %v isLive %v, want %v false", text, it.IsLiveContent, it.IsLive, want)
		}
		if it.Uploaded <= 0 {
			t.Errorf("%q: no date read", text)
		}
	}
}
