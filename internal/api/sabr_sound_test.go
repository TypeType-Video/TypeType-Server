package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"typetype.dev/server/internal/aac"
	"typetype.dev/server/internal/plugins"
	"typetype.dev/server/internal/sabr"
)

// toneYoutube serves two seconds of a real AAC track, one second a piece.
type toneYoutube struct {
	*httptest.Server
	init   []byte
	pieces [][]byte
}

func bigPart(typ byte, payload []byte) []byte {
	return append(binary.LittleEndian.AppendUint32([]byte{typ, 240}, uint32(len(payload))), payload...)
}

func (y *toneYoutube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	io.Copy(io.Discard, r.Body)
	if r.URL.Path != "/videoplayback" {
		json.NewEncoder(w).Encode(map[string]any{"durationMs": 2000, "serverAbrStreamingUrl": y.URL + "/videoplayback",
			"adaptiveFormats": []map[string]any{
				{"itag": 160, "mimeType": `video/mp4; codecs="avc1.4d400c"`, "height": 144, "approxDurationMs": "2000"},
				{"itag": 140, "mimeType": `audio/mp4; codecs="mp4a.40.2"`, "approxDurationMs": "2000"}}})
		return
	}
	send := func(id, itag, seq uint64, data []byte) {
		head := [][]byte{field(1, id), field(3, itag), field(9, seq), field(11, (seq-1)*1000), field(12, 1000)}
		if seq == 0 {
			head = [][]byte{field(1, id), field(3, itag), field(8, 1)}
		}
		w.Write(umpPart(20, head...))
		w.Write(bigPart(21, append([]byte{byte(id)}, data...)))
		w.Write(umpPart(22, []byte{byte(id)}))
	}
	send(1, 140, 0, y.init)
	send(2, 160, 0, []byte("init"))
	for i, p := range y.pieces {
		send(1, 140, uint64(i+1), p)
		send(2, 160, uint64(i+1), []byte("picture"))
	}
}

func newToneYoutube(t *testing.T) *toneYoutube {
	t.Helper()
	b, err := os.ReadFile("../aac/testdata/tone-stereo.mp4")
	if err != nil {
		t.Fatal(err)
	}
	y := &toneYoutube{}
	var piece []byte
	for at := 0; at+8 <= len(b); {
		size := int(binary.BigEndian.Uint32(b[at:]))
		box := b[at : at+size]
		switch string(box[4:8]) {
		case "ftyp", "moov":
			y.init = append(y.init, box...)
		case "moof":
			piece = bytes.Clone(box)
		case "mdat":
			y.pieces = append(y.pieces, append(piece, box...))
		}
		at += size
	}
	y.Server = httptest.NewServer(y)
	t.Cleanup(y.Close)
	return y
}

// fakeEars hears one user and answers what mute says.
type fakeEars struct {
	mu    sync.Mutex
	clips map[int]plugins.AudioClip
	sizes map[int]int
	calls int
	mute  func(ctx context.Context, c plugins.AudioClip) ([]plugins.Moment, bool)
	rush  func(now <-chan struct{}) []plugins.Moment
}

func (f *fakeEars) Hears() bool { return true }

func (f *fakeEars) Listens(user string) bool { return user == "listener" }

func (f *fakeEars) Hear(ctx context.Context, _ string, c plugins.AudioClip, piece plugins.Piece) ([]plugins.Moment, bool) {
	f.mu.Lock()
	f.calls++
	f.clips[c.Piece], f.sizes[c.Piece] = c, len(piece.Sound)
	f.mu.Unlock()
	if f.rush != nil {
		return f.rush(piece.Now), true
	}
	return f.mute(ctx, c)
}

type soundBench struct {
	s    *Server
	y    *toneYoutube
	ears *fakeEars
}

func newSoundBench(t *testing.T, mute func(context.Context, plugins.AudioClip) ([]plugins.Moment, bool)) *soundBench {
	y := newToneYoutube(t)
	s := &Server{Log: slog.New(slog.DiscardHandler), Sabr: sabr.NewStore(sabr.Options{TokenURL: y.URL, Idle: time.Minute, BudgetBytes: 64 << 20}), blocks: newBlocks()}
	e := &fakeEars{clips: map[int]plugins.AudioClip{}, sizes: map[int]int{}, mute: mute}
	s.sounds = newSounds(s.Sabr, e, func(r *http.Request) string { return r.Header.Get("X-User") }, nil)
	return &soundBench{s: s, y: y, ears: e}
}

func (b *soundBench) play(t *testing.T, user string) *sabr.Session {
	t.Helper()
	info, err := b.s.Sabr.Token().Info(t.Context(), "video")
	if err != nil {
		t.Fatal(err)
	}
	ss := b.s.Sabr.Create(info, "video", user, info.SelectVideo(160), info.SelectAudio(140, ""), 0, false, 0)
	t.Cleanup(func() { b.s.Sabr.Release(ss) })
	return ss
}

func (b *soundBench) piece(t *testing.T, ss *sabr.Session, seq int, rang string) []byte {
	t.Helper()
	r := httptest.NewRequest("GET", "/media", nil)
	r.SetPathValue("sessionId", ss.ID)
	r.SetPathValue("itag", "140")
	r.SetPathValue("seq", strconv.Itoa(seq))
	if rang != "" {
		r.Header.Set("Range", rang)
	}
	w := httptest.NewRecorder()
	b.s.sabrMedia(false)(w, r)
	if w.Code != http.StatusOK && w.Code != http.StatusPartialContent {
		t.Fatalf("piece %d: %d %s", seq, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

func TestAPluginSilencesWhatItsUserHearsOnly(t *testing.T) {
	b := newSoundBench(t, func(_ context.Context, c plugins.AudioClip) ([]plugins.Moment, bool) {
		if c.Piece == 2 {
			return []plugins.Moment{{StartMs: 900, EndMs: 1200}}, true
		}
		return []plugins.Moment{{StartMs: 200, EndMs: 400}}, true
	})
	ss := b.play(t, "listener")
	second, first := b.piece(t, ss, 2, ""), b.piece(t, ss, 1, "")
	track, _ := aac.NewTrack(b.y.init)
	want := bytes.Clone(b.y.pieces[0])
	if n := track.Mute(want, []aac.Span{{StartMs: 200, EndMs: 400}, {StartMs: 900, EndMs: 1200}}); n == 0 || bytes.Equal(want, b.y.pieces[0]) {
		t.Fatalf("the bench mutes nothing: %d frames", n)
	}
	if !bytes.Equal(first, want) {
		t.Fatal("the piece is not the original with its moment, and the start of the next one's, silenced")
	}
	want = bytes.Clone(b.y.pieces[1])
	track.Mute(want, []aac.Span{{StartMs: 900, EndMs: 1200}})
	if !bytes.Equal(second, want) {
		t.Fatal("the second piece is wrong")
	}
	if got := b.piece(t, ss, 2, "bytes=100-4999"); !bytes.Equal(got, want[100:5000]) {
		t.Fatal("a byte range is not cut from the silenced piece")
	}
	if c := b.ears.clips[2]; b.ears.calls != 2 || c.LeadMs < 900 || c.LeadMs > 1100 || b.ears.sizes[2] < 3*b.ears.sizes[1]/2 || !b.ears.clips[1].Waiting {
		t.Fatalf("%d calls, second clip %+v, sizes %v", b.ears.calls, c, b.ears.sizes)
	}
	other := b.play(t, "somebody")
	for seq, piece := range b.y.pieces {
		if !bytes.Equal(b.piece(t, other, seq+1, ""), piece) {
			t.Fatalf("piece %d changed for a user without the plugin", seq+1)
		}
	}
	if b.ears.calls != 2 {
		t.Fatal("somebody without the plugin was heard")
	}
}

func TestASessionOpenedWithoutTheAccountIsHeardForWhoeverPlaysIt(t *testing.T) {
	b := newSoundBench(t, func(context.Context, plugins.AudioClip) ([]plugins.Moment, bool) {
		return []plugins.Moment{{StartMs: 200, EndMs: 400}}, true
	})
	ss := b.play(t, "")
	if !bytes.Equal(b.piece(t, ss, 1, ""), b.y.pieces[0]) {
		t.Fatal("the piece changed before anybody said who plays")
	}
	r := httptest.NewRequest("POST", "/position", nil)
	r.Header.Set("X-User", "listener")
	if b.s.sounds.of(r, ss) == nil {
		t.Fatal("the session of a user with the plugin is not heard")
	}
	if bytes.Equal(b.piece(t, ss, 1, ""), b.y.pieces[0]) {
		t.Fatal("a later request without the account is not silenced")
	}
	r.Header.Set("X-User", "somebody")
	if b.s.sounds.of(r, b.play(t, "")) != nil {
		t.Fatal("somebody without the plugin is heard")
	}
}

func TestThePieceThePlayerWaitsForIsHeardAlone(t *testing.T) {
	var at, most, first atomic.Int32
	b := newSoundBench(t, func(_ context.Context, c plugins.AudioClip) ([]plugins.Moment, bool) {
		first.CompareAndSwap(0, int32(c.Piece))
		if n := at.Add(1); n > most.Load() {
			most.Store(n)
		}
		time.Sleep(50 * time.Millisecond)
		at.Add(-1)
		return nil, true
	})
	ss := b.play(t, "listener")
	b.piece(t, ss, 2, "")
	b.piece(t, ss, 1, "")
	if most.Load() != 1 || first.Load() != 1 {
		t.Fatalf("%d pieces at once, piece %d first", most.Load(), first.Load())
	}
}

func TestASlowPluginLetsTheSoundGo(t *testing.T) {
	b := newSoundBench(t, func(ctx context.Context, _ plugins.AudioClip) ([]plugins.Moment, bool) {
		<-ctx.Done()
		return nil, false
	})
	ss := b.play(t, "listener")
	for _, limit := range []time.Duration{soundWait + time.Second, 100 * time.Millisecond} {
		started := time.Now()
		if !bytes.Equal(b.piece(t, ss, 1, ""), b.y.pieces[0]) {
			t.Fatal("the piece changed")
		}
		if took := time.Since(started); took > limit {
			t.Fatalf("waited %s, want at most %s", took, limit)
		}
	}
}

func TestAPluginAnswersBeforeThePlayerGoesOn(t *testing.T) {
	b := newSoundBench(t, nil)
	b.ears.rush = func(now <-chan struct{}) []plugins.Moment {
		<-now
		return []plugins.Moment{{StartMs: 0, EndMs: 60_000}}
	}
	ss := b.play(t, "listener")
	started := time.Now()
	if bytes.Equal(b.piece(t, ss, 1, ""), b.y.pieces[0]) {
		t.Fatal("the answer came too late")
	}
	if took := time.Since(started); took < soundWait-soundRush-500*time.Millisecond || took > soundWait {
		t.Fatalf("waited %s", took)
	}
}
