package api

import (
	"fmt"
	"testing"
	"time"
)

func TestMediaLinksLastAsLongAsTheirAddress(t *testing.T) {
	in := func(d time.Duration) int64 { return time.Now().Add(d).Unix() }
	for name, c := range map[string]struct {
		url  string
		want time.Duration
	}{
		"Bilibili, two hours":          {fmt.Sprintf("https://a.bilivideo.com/x.m4s?deadline=%d&e=1", in(2*time.Hour)), 2*time.Hour - 30*time.Second},
		"NicoNico segment, a day":      {fmt.Sprintf("https://asset.domand.nicovideo.jp/x.cmfv?Expires=%d", in(24*time.Hour)), mediaMaxLife},
		"NicoNico playlist, no date":   {"https://delivery.domand.nicovideo.jp/hlsbid/a/playlists/media/v.m3u8?session=abc", mediaMaxLife},
		"already expired":              {fmt.Sprintf("https://a.bilivideo.com/x.m4s?deadline=%d", in(-time.Minute)), 0},
		"the earliest date is the one": {fmt.Sprintf("https://a.bilivideo.com/x.m4s?Expires=%d&deadline=%d", in(5*time.Hour), in(time.Hour)), time.Hour - 30*time.Second},
	} {
		if got := mediaTTL(c.url); got > c.want || got < c.want-2*time.Second {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
