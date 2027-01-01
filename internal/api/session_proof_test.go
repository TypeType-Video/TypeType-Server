package api

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"typetype.dev/server/internal/sabr"
)

// proofYoutube is a token service and a googlevideo in one. Its player always answers; what its media does depends on
// the video: "fine" plays, "held" plays its start on hold, any other one asks for a reload that is refused.
type proofYoutube struct{ *httptest.Server }

func field(num int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(num)<<3), v)
}

func bytesPart(num int, b []byte) []byte {
	return append(binary.AppendUvarint(binary.AppendUvarint(nil, uint64(num)<<3|2), uint64(len(b))), b...)
}

func umpPart(typ byte, payload ...[]byte) []byte {
	b := []byte{typ, 0}
	for _, p := range payload {
		b = append(b, p...)
	}
	b[1] = byte(len(b) - 2)
	return b
}

func (y *proofYoutube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("videoId")
	switch r.URL.Path {
	case "/youtube/sabr/session":
		json.NewEncoder(w).Encode(map[string]any{"durationMs": 19_000, "serverAbrStreamingUrl": y.URL + "/videoplayback?videoId=" + id,
			"adaptiveFormats": []map[string]any{
				{"itag": 160, "mimeType": `video/mp4; codecs="avc1.4d400c"`, "height": 144, "approxDurationMs": "19000"},
				{"itag": 140, "mimeType": `audio/mp4; codecs="mp4a.40.2"`, "approxDurationMs": "19000"}}})
	case "/videoplayback":
		io.Copy(io.Discard, r.Body)
		if strings.HasPrefix(id, "fine") || strings.HasPrefix(id, "held") {
			status := uint64(1)
			if strings.HasPrefix(id, "held") {
				status = 2
			}
			w.Write(umpPart(58, field(1, status)))
			for i, itag := range []uint64{160, 140} {
				n := uint64(i + 1)
				w.Write(umpPart(20, field(1, n), field(3, itag), field(9, 1), field(11, 9000), field(12, 5000)))
				w.Write(umpPart(21, []byte{byte(n), 'm'}))
				w.Write(umpPart(22, []byte{byte(n)}))
			}
			return
		}
		w.Write(umpPart(58, field(1, 1)))
		w.Write(umpPart(46, bytesPart(1, bytesPart(1, []byte("again")))))
	default:
		http.Error(w, `{"error":"YouTube MWEB player response is UNPLAYABLE: Video unavailable"}`, http.StatusInternalServerError)
	}
}

func proofServer(t *testing.T) *acceptance {
	y := &proofYoutube{}
	y.Server = httptest.NewServer(y)
	t.Cleanup(y.Close)
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Sabr: sabr.NewStore(sabr.Options{TokenURL: y.URL}), blocks: newBlocks()}
	s.acceptance = &acceptance{s: s, health: newYoutubeHealth(nil)}
	s.acceptance.player = s.acceptance.serves
	return s.acceptance
}

func TestASessionIsAcceptedOnlyOnceItsMediaArrives(t *testing.T) {
	a := proofServer(t)
	for video, want := range map[string]bool{"fine": true, "held": false, "gone": false} {
		if got := a.accepts(t.Context(), video, checkAtMs, ""); got != want {
			t.Errorf("%s: accepted %v, want %v", video, got, want)
		}
	}
}

func TestAnExitThatSendsNoMediaServesNothing(t *testing.T) {
	a := proofServer(t)
	for video, want := range map[string]error{"fine": nil, "held": nil, "gone": errNoMedia} {
		if err := a.serves(t.Context(), video, ""); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", video, err, want)
		}
	}
	a.lastVideo = "gone"
	if a.s.exitServes(t.Context(), "refused", "") {
		t.Error("an exit that plays neither the last video nor the reference counts as serving")
	}
	a.lastVideo = "fine"
	if !a.s.exitServes(t.Context(), "refused", "") {
		t.Error("an exit that still plays the last video was blamed for a refused one")
	}
}
