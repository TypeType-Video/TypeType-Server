package api

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"typetype.dev/server/internal/cache"
)

func nicoPlaylist(segments int) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-MAP:URI=\"https://asset.domand.nicovideo.jp/a/init01.cmfv?s=1\"\n#EXT-X-KEY:METHOD=AES-128,URI=\"https://delivery.domand.nicovideo.jp/key?s=1\"\n")
	for i := range segments {
		fmt.Fprintf(&b, "#EXTINF:6.0,\nhttps://asset.domand.nicovideo.jp/a/%02d.cmfv?s=1\n", i)
	}
	return b.String()
}

// TestAPlaylistIsConvertedWholeOrRefused runs against the test store (TEST_DRAGONFLY_URL).
func TestAPlaylistIsConvertedWholeOrRefused(t *testing.T) {
	redis := os.Getenv("TEST_DRAGONFLY_URL")
	if redis == "" {
		t.Skip("TEST_DRAGONFLY_URL not set")
	}
	c, err := cache.Open(redis)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Cache: c}
	base, bid := "https://delivery.domand.nicovideo.jp/a/playlist.m3u8", "bid"
	text, err := s.rewriteProviderHLS(t.Context(), nicoPlaylist(1500), base, &bid)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(text, "../media/m1_"); n != 1502 || strings.Contains(text, "nicovideo.jp") {
		t.Fatalf("%d addresses converted out of 1502", n)
	}
	_, after, _ := strings.Cut(text, "../media/")
	if _, ok, err := c.Get(t.Context(), "provider-media:v1:"+after[:27]); !ok || err != nil {
		t.Fatalf("the first handle is not stored: %v", err)
	}
	c.Close()
	if text, err := s.rewriteProviderHLS(t.Context(), nicoPlaylist(3), base, &bid); err == nil {
		t.Fatalf("a playlist whose handles are not stored was served: %s", text)
	}
}
