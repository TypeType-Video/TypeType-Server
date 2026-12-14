package sabr

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

const fakeSegmentMs = 5000

// fakeYoutube is a token service and a googlevideo in one: it serves ten minutes of five-second segments from the
// asked time, only to URLs minted for its current exit.
type fakeYoutube struct {
	*httptest.Server
	mu      sync.Mutex
	exit    int
	lmt     int
	life    time.Duration
	minted  int
	rounds  int
	refused int
	down    bool
}

func newFakeYoutube(t *testing.T) *fakeYoutube {
	f := &fakeYoutube{lmt: 7, life: 6 * time.Hour}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

func (f *fakeYoutube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path != "/videoplayback" {
		f.minted++
		if f.down {
			http.Error(w, `{"error":"down"}`, http.StatusInternalServerError)
			return
		}
		lmt := strconv.Itoa(f.lmt)
		json.NewEncoder(w).Encode(map[string]any{"durationMs": 600_000,
			"serverAbrStreamingUrl": f.URL + "/videoplayback?exit=" + strconv.Itoa(f.exit) + "&expire=" + strconv.FormatInt(time.Now().Add(f.life).Unix(), 10),
			"adaptiveFormats": []map[string]any{
				{"itag": 248, "lastModified": lmt, "mimeType": `video/webm; codecs="vp9"`, "height": 1080, "approxDurationMs": "600000"},
				{"itag": 251, "lastModified": lmt, "mimeType": `audio/webm; codecs="opus"`, "approxDurationMs": "600000"}}})
		return
	}
	if r.URL.Query().Get("exit") != strconv.Itoa(f.exit) {
		f.refused++
		w.WriteHeader(http.StatusForbidden)
		return
	}
	f.rounds++
	body, _ := io.ReadAll(r.Body)
	at := int64(varintField(bytesField(body, 1), 28))
	var out bytes.Buffer
	for id, itag := range []int{248, 251} {
		var init pw
		init.varint(1, uint64(id))
		init.varint(3, uint64(itag))
		init.varint(8, 1)
		umpPart(&out, 20, init.b)
		umpPart(&out, 21, []byte{byte(id), 'i'})
		umpPart(&out, 22, []byte{byte(id)})
		for seq := at/fakeSegmentMs + 1; seq < at/fakeSegmentMs+4; seq++ {
			var h pw
			h.varint(1, uint64(id))
			h.varint(3, uint64(itag))
			h.varint(9, uint64(seq))
			h.varint(11, uint64((seq-1)*fakeSegmentMs))
			h.varint(12, fakeSegmentMs)
			umpPart(&out, 20, h.b)
			umpPart(&out, 21, append([]byte{byte(id)}, make([]byte, 1000)...))
			umpPart(&out, 22, []byte{byte(id)})
		}
	}
	w.Write(out.Bytes())
}

func (f *fakeYoutube) set(change func()) {
	f.mu.Lock()
	change()
	f.mu.Unlock()
}

func (f *fakeYoutube) counts() (minted, rounds, refused int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.minted, f.rounds, f.refused
}

// playOn creates a session at startMs and waits until it plays.
func (f *fakeYoutube) playOn(t *testing.T, st *Store, startMs int64) *Session {
	t.Helper()
	info, err := st.Token().Info(context.Background(), "video")
	if err != nil {
		t.Fatal(err)
	}
	s := st.Create(info, "video", "user", info.SelectVideo(248), info.SelectAudio(251, ""), startMs, false, 0)
	t.Cleanup(func() { st.Release(s) })
	if !plays(s, startMs) {
		t.Fatalf("the session does not play: %q %q", s.failKind, s.failMsg)
	}
	return s
}

// plays asks for the window at ms as a player does, until it is ready or the session failed.
func plays(s *Session, ms int64) bool {
	req := DefaultWindowRequest()
	req.PlayerTimeMs, req.BufferGoalMs = ms, 8000
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		if s.BuildWindow(&req).Ready {
			return true
		}
		if kind, _ := s.Failure(); kind != "" {
			return false
		}
		s.Wait(context.Background(), 100*time.Millisecond)
	}
	return false
}
