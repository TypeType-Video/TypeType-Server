package api

import (
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"typetype.dev/server/internal/config"
	"typetype.dev/server/internal/plugins"
)

func pluginTestServer() *Server {
	s := &Server{Cfg: &config.Config{JWTSecret: "test"}}
	s.plugins = plugins.NewManager(nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), plugins.Options{MediaKey: []byte("k")})
	return s
}

func TestMediaLinkKeepsRelativeURIsUnderTheSignedDirectory(t *testing.T) {
	s := pluginTestServer()
	link := s.mediaLink("dev.example.peertube", "https://cdn.example.org/hls/abc/master.m3u8?token=1")
	tok, tail, _ := strings.Cut(strings.TrimPrefix(link, "/plugins/media/"), "/")
	if tail != "master.m3u8?token=1" {
		t.Fatalf("tail = %q", tail)
	}
	id, base, _, ok := s.plugins.VerifyMedia(tok)
	if !ok || id != "dev.example.peertube" || base != "https://cdn.example.org/hls/abc/" {
		t.Fatalf("token = %q %q %v", id, base, ok)
	}
	if s.mediaLink("dev.example.peertube", "http://cdn.example.org/a.mp4") != "" {
		t.Fatal("plain http must not be linked")
	}
}

func TestRewriteManifestProxiesAbsoluteURIs(t *testing.T) {
	s := pluginTestServer()
	hls := strings.Join([]string{
		"#EXTM3U",
		`#EXT-X-MAP:URI="https://cdn.example.org/v/init.mp4",BYTERANGE="100@0"`,
		`#EXT-X-MEDIA:TYPE=AUDIO,URI="audio.m3u8"`,
		"#EXTINF:4.0,",
		"https://other.example.net/seg-1.mp4",
		"seg-2.mp4",
		"http://cdn.example.org/plain.mp4",
	}, "\n")
	out := strings.Split(s.rewriteManifest("p.example.one", time.Now().Add(time.Hour).Unix(), "hls", "hls/master.m3u8", hls), "\n")
	if !strings.HasPrefix(out[1], `#EXT-X-MAP:URI="../../pm1.`) || !strings.HasSuffix(out[1], `/init.mp4",BYTERANGE="100@0"`) {
		t.Fatalf("map = %q", out[1])
	}
	if out[2] != `#EXT-X-MEDIA:TYPE=AUDIO,URI="audio.m3u8"` || out[5] != "seg-2.mp4" {
		t.Fatalf("relative URIs must stay: %q %q", out[2], out[5])
	}
	if !strings.HasPrefix(out[4], "../../pm1.") || !strings.HasSuffix(out[4], "/seg-1.mp4") {
		t.Fatalf("absolute segment = %q", out[4])
	}
	if out[6] != "" {
		t.Fatalf("plain http segment must be dropped: %q", out[6])
	}
	dash := `<MPD xmlns="urn:mpeg:dash:schema:mpd:2011"><BaseURL>https://cdn.example.org/v/</BaseURL>` +
		`<SegmentTemplate media="https://cdn.example.org/v/$Number$.m4s?a=1&amp;b=2"/></MPD>`
	got := s.rewriteManifest("p.example.one", time.Now().Add(time.Hour).Unix(), "dash", "manifest.mpd", dash)
	if strings.Contains(got, "https://cdn.example.org") || !strings.Contains(got, `?a=1&amp;b=2"`) || !strings.Contains(got, "<BaseURL>../pm1.") {
		t.Fatalf("dash = %s", got)
	}
}

func TestRelativeMediaLinksResolveUnderAnyAPIPrefix(t *testing.T) {
	s := pluginTestServer()
	link := s.mediaLink("p.example.one", "https://other.example.net/v/seg-1.mp4")
	playlist, _ := url.Parse("https://watch.example.org/api/plugins/media/pm1.tok/hls/abc/master.m3u8")
	rel, _ := url.Parse(relativeMediaLink("hls/abc/master.m3u8", link))
	if got := playlist.ResolveReference(rel).Path; got != "/api"+link {
		t.Fatalf("resolved = %q, want %q", got, "/api"+link)
	}
}

func TestALivePlaylistKeepsItsSegmentURLsAcrossRefreshes(t *testing.T) {
	s := pluginTestServer()
	exp := time.Now().Add(time.Hour).Unix()
	live := "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:40\n#EXTINF:2.0,\nhttps://segments.example.net/live/seg-40.ts\n"
	first := s.rewriteManifest("p.example.one", exp, "hls", "live/index.m3u8", live)
	time.Sleep(1100 * time.Millisecond)
	if again := s.rewriteManifest("p.example.one", exp, "hls", "live/index.m3u8", live); again != first {
		t.Fatalf("segment URL changed between refreshes:\n%s\n%s", first, again)
	}
	seg := strings.Split(first, "\n")[3]
	tok, _, _ := strings.Cut(strings.TrimPrefix(seg, "../../"), "/")
	if _, _, got, ok := s.plugins.VerifyMedia(tok); !ok || got != exp {
		t.Fatalf("segment token expiry = %d %v, want the playlist's %d", got, ok, exp)
	}
}
