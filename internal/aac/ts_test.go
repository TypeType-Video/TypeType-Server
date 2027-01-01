package aac

import (
	"bytes"
	"os"
	"testing"
)

func segmentTS(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/tone.ts")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTheSoundOfATransportStreamIsSilencedInPlace(t *testing.T) {
	whole := segmentTS(t)
	s, ok := NewStream(nil)
	if !ok {
		t.Fatal("no stream")
	}
	_, _, before, ok := transport{}.sound(whole)
	if !ok || len(before) < 130 || len(before) > 150 {
		t.Fatalf("%d frames for three seconds", len(before))
	}
	from := before[0].start
	cut := bytes.Clone(whole)
	if n := s.Mute(cut, []Span{{from + 1000, from + 1500}}); n < 24 || n > 27 {
		t.Fatalf("%d frames for half a second", n)
	}
	es, runs, after, ok := transport{}.sound(cut)
	if !ok || len(after) != len(before) {
		t.Fatalf("the stream broke: %d frames", len(after))
	}
	for i, f := range after {
		inside := f.start < from+1500 && 2*f.end-f.start > from+1000
		if f != before[i] || inside != silent(t, f.config, es[f.at:f.at+f.size]) {
			t.Fatalf("frame at %d ms, inside %v", f.start-from, inside)
		}
	}
	for _, r := range runs {
		copy(cut[r.at:r.at+r.n], whole[r.at:r.at+r.n])
	}
	if !bytes.Equal(cut, whole) {
		t.Fatal("something outside the sound changed")
	}
}

func TestATransportStreamPlaysFromWhereAsked(t *testing.T) {
	whole := segmentTS(t)
	all, from := transport{}.ADTS(nil, whole, 0)
	part, at := transport{}.ADTS(nil, whole, from+2000)
	if at < from+1970 || at > from+2000 || !bytes.HasSuffix(all, part) {
		t.Fatalf("starts at %d ms", at-from)
	}
	if ms, ok := DurationMs(part); !ok || ms < 950 || ms > 1080 {
		t.Fatalf("%d ms left", ms)
	}
}

func TestABrokenTransportStreamIsLeftAlone(t *testing.T) {
	whole := segmentTS(t)
	shifted := bytes.Clone(whole)
	shifted[188*40] = 0
	for _, b := range [][]byte{nil, whole[:1000], whole[:188], shifted} {
		copied := bytes.Clone(b)
		if n := (transport{}).Mute(copied, []Span{{0, 90_000}}); n != 0 || !bytes.Equal(copied, b) {
			t.Errorf("%d bytes: %d frames changed", len(b), n)
		}
		if s, _ := (transport{}).ADTS(nil, b, 0); s != nil {
			t.Errorf("a stream from %d bytes", len(b))
		}
	}
}
