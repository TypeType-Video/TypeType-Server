package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"typetype.dev/server/internal/aac"
	"typetype.dev/server/internal/plugins"
)

type vodBench struct {
	*vodSounds
	ears    *fakeEars
	segment []byte
	mu      sync.Mutex
	asked   []string
}

func newVodBench(t *testing.T, mute ...plugins.Moment) *vodBench {
	t.Helper()
	segment, err := os.ReadFile("../aac/testdata/tone.ts")
	if err != nil {
		t.Fatal(err)
	}
	b := &vodBench{segment: segment}
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		b.asked = append(b.asked, r.URL.RequestURI())
		b.mu.Unlock()
		switch r.URL.Path {
		case "/hls/master.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nvariant.m3u8?q=audio&s=1\n")
		case "/hls/variant.m3u8":
			fmt.Fprint(w, "#EXTM3U\n")
			for i := range 6 {
				fmt.Fprintf(w, "#EXTINF:3.000,\nsegment.ts?x=%d&s=2\n", i)
			}
			fmt.Fprint(w, "#EXT-X-ENDLIST\n")
		default:
			w.Header().Set("Content-Type", "video/mp2t")
			w.Write(segment)
		}
	}))
	t.Cleanup(live.Close)
	b.ears = &fakeEars{clips: map[int]plugins.AudioClip{}, sizes: map[int]int{}, mute: func(_ context.Context, c plugins.AudioClip) (out []plugins.Moment, _ bool) {
		for _, m := range mute {
			if m.StartMs < c.EndMs && m.EndMs > c.StartMs {
				out = append(out, m)
			}
		}
		return out, true
	}}
	b.vodSounds = newVodSounds(&twitch{base: live.URL, streams: live.Client()}, b.ears, func(id, raw string) string { return id + "|" + raw })
	return b
}

func (b *vodBench) get(t *testing.T, user, file string) *httptest.ResponseRecorder {
	t.Helper()
	name, _, _ := strings.Cut(file, "?")
	r := httptest.NewRequest("GET", "/twitch/heard/token/"+file, nil)
	r.SetPathValue("file", name)
	w := httptest.NewRecorder()
	b.serve(w, r, vodLink{User: user, Video: "42", Audio: "a=1"})
	return w
}

func TestAVodOnlyGoesThroughTheServerForWhoHearsIt(t *testing.T) {
	b := newVodBench(t)
	answer := liveResponse{200, []byte(`{"video":{"id":"42"},"hlsUrl":"/live/hls/master.m3u8?c=42","audioUrl":"/live/hls/master.m3u8?a=1&c=42"}`)}
	if got := b.through("somebody", "42", answer); !bytes.Equal(got.body, answer.body) {
		t.Fatalf("changed for a user with no plugin: %s", got.body)
	}
	if got := (*vodSounds)(nil).through("listener", "42", answer); !bytes.Equal(got.body, answer.body) {
		t.Fatalf("changed without the live service: %s", got.body)
	}
	var out struct{ HLSURL, AudioURL string }
	if err := json.Unmarshal(b.through("listener", "42", answer).body, &out); err != nil {
		t.Fatal(err)
	}
	for _, link := range []string{out.HLSURL, out.AudioURL} {
		if !strings.HasPrefix(link, "/api/twitch/heard/"+vodHeard) || !strings.Contains(link, `"v":"42"`) {
			t.Fatalf("link %s", link)
		}
	}
	refused := liveResponse{403, []byte(`{"error":"restricted"}`)}
	if got := b.through("listener", "42", refused); got.status != 403 || !bytes.Equal(got.body, refused.body) {
		t.Fatalf("a refusal became %d %s", got.status, got.body)
	}
}

func TestAPluginSilencesAVodWhereItSays(t *testing.T) {
	b := newVodBench(t, plugins.Moment{StartMs: 7000, EndMs: 7500})
	list := b.get(t, "listener", "variant.m3u8?q=1080&s=1").Body.String()
	var files []string
	for line := range strings.Lines(list) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "segment") {
			files = append(files, line)
		}
	}
	if len(files) != 6 || files[2] != "segment.ts?piece=2&x=2&s=2" {
		t.Fatalf("playlist %v", files)
	}
	if got := b.get(t, "listener", files[0]); !bytes.Equal(got.Body.Bytes(), b.segment) {
		t.Fatal("a piece with nothing to silence changed")
	}
	got := b.get(t, "listener", files[2]).Body.Bytes()
	want := bytes.Clone(b.segment)
	s, _ := aac.NewStream(nil)
	_, first := s.ADTS(nil, want, 0)
	s.Mute(want, []aac.Span{{StartMs: first + 1000, EndMs: first + 1500}})
	if !bytes.Equal(got, want) || bytes.Equal(got, b.segment) {
		t.Fatal("the silence is not one second into the third piece")
	}
	if got := b.get(t, "somebody", files[2]); !bytes.Equal(got.Body.Bytes(), b.segment) {
		t.Fatal("silenced for somebody else")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, uri := range b.asked {
		if strings.Contains(uri, vodPieceParam) {
			t.Fatalf("the live service would refuse %s", uri)
		}
	}
}

func TestTheNextPiecesOfAVodAreHeardAheadWithTheSoundBefore(t *testing.T) {
	b := newVodBench(t)
	b.get(t, "listener", "segment.ts?piece=2&x=2&s=2")
	h := b.of(vodLink{User: "listener", Video: "42", Audio: "a=1"})
	for _, seq := range []int{2, 3, 4, 5} {
		<-h.listen(seq).done
	}
	b.ears.mu.Lock()
	defer b.ears.mu.Unlock()
	if len(b.ears.clips) != 4 || b.ears.calls != 4 {
		t.Fatalf("%d pieces heard in %d calls", len(b.ears.clips), b.ears.calls)
	}
	for seq, c := range b.ears.clips {
		if c.VideoURL != "https://www.twitch.tv/videos/42" || c.StartMs != int64(seq)*3000 || c.EndMs != c.StartMs+3000 || c.LeadMs < 2900 || c.LeadMs > 3000 {
			t.Errorf("piece %d: %+v", seq, c)
		}
		if c.Waiting != (seq == 2) {
			t.Errorf("piece %d waiting: %v", seq, c.Waiting)
		}
	}
}
