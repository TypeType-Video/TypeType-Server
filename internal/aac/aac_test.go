package aac

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"typetype.dev/server/internal/mp4"
)

type reader struct {
	b []byte
	n int
}

func (r *reader) get(n int) int {
	v := 0
	for range n {
		v = v<<1 | int(r.b[r.n>>3]>>(7-r.n&7)&1)
		r.n++
	}
	return v
}

// silent walks a frame the way a decoder does and says whether it holds no sound at all and ends with the frame.
func silent(t *testing.T, c Config, frame []byte) bool {
	t.Helper()
	r := &reader{b: append(slices.Clone(frame), 0, 0)}
	pairs := int(c.channels) - 1
	if r.get(3) != pairs || r.get(4) != 0 {
		return false
	}
	stream := func() bool { return r.get(1+2+1) == 0 && r.get(6) == 0 && r.get(1) == 0 }
	switch c.channels {
	case 1:
		if r.get(8) != 0 || !stream() || r.get(3) != 0 {
			return false
		}
	case 2:
		if r.get(1) != 1 || !stream() || r.get(2) != 0 || r.get(11) != 0 || r.get(11) != 0 {
			return false
		}
	}
	for {
		switch id := r.get(3); id {
		case fillElement:
			n := r.get(4)
			if n == 15 {
				n += r.get(8) - 1
			}
			r.n += 8 * n
			if r.n > len(frame)*8 {
				return false
			}
		case endElement:
			return (r.n+7)/8 == len(frame)
		default:
			return false
		}
	}
}

func TestASilentFrameFitsAnySize(t *testing.T) {
	for _, c := range []Config{{rate: 4, channels: 1}, {rate: 4, channels: 2}} {
		for size := 8; size <= 1600; size++ {
			frame := bytes.Repeat([]byte{0xff}, size)
			if c.Silence(frame); !silent(t, c, frame) {
				t.Fatalf("%d channels, %d bytes: % x", c.channels, size, frame[:8])
			}
		}
		short := []byte{0x21, 0x10, 0x04}
		if c.Silence(short); !bytes.Equal(short, []byte{0x21, 0x10, 0x04}) {
			t.Fatal("a frame with no room must stay as it was")
		}
	}
}

func tone(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/tone-" + name + ".mp4")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMuteTouchesOnlyItsSpans(t *testing.T) {
	for _, name := range []string{"mono", "stereo"} {
		whole := tone(t, name)
		track, ok := NewTrack(whole)
		if !ok {
			t.Fatal("the tone is plain AAC")
		}
		samples, ok := mp4.Samples(whole)
		if !ok || len(samples) < 80 {
			t.Fatalf("%s: %d samples", name, len(samples))
		}
		cut := bytes.Clone(whole)
		n := track.Mute(cut, []Span{{500, 700}, {1900, 9000}})
		if len(cut) != len(whole) || n == 0 {
			t.Fatalf("%s: %d frames, %d bytes became %d", name, n, len(whole), len(cut))
		}
		kept := bytes.Clone(cut)
		for _, s := range samples {
			from, to := track.ms(s.Start), track.ms(s.Start+2*s.Ticks)
			frame := cut[s.At : s.At+s.Size]
			if inside := from < 700 && to > 500 || to > 1900; inside != silent(t, track.config, frame) {
				t.Fatalf("%s: frame at %d ms, inside %v", name, from, inside)
			}
			copy(kept[s.At:], whole[s.At:s.At+s.Size])
		}
		if !bytes.Equal(kept, whole) {
			t.Fatalf("%s: something outside the frames changed", name)
		}
	}
}

func TestTheStreamStartsWhereAsked(t *testing.T) {
	whole := tone(t, "stereo")
	track, _ := NewTrack(whole)
	stream, from := track.ADTS(nil, whole, 1000)
	if from < 970 || from > 1000 {
		t.Fatalf("starts at %d ms", from)
	}
	frames := 0
	for at := 0; at < len(stream); frames++ {
		h := stream[at:]
		if h[0] != 0xff || h[1] != 0xf1 {
			t.Fatalf("frame %d has no header", frames)
		}
		at += int(h[3]&3)<<11 | int(h[4])<<3 | int(h[5])>>5
	}
	if frames < 40 || frames > 46 {
		t.Fatalf("%d frames for one second", frames)
	}
}

func TestOtherFormatsAreRefused(t *testing.T) {
	for _, b := range [][]byte{nil, {0x12}, {0x2b, 0x92}, {0x12, 0x30}, {0x17, 0x90}} {
		if _, ok := ParseConfig(b); ok {
			t.Errorf("% x accepted", b)
		}
	}
	whole := tone(t, "mono")
	track, _ := NewTrack(whole)
	for _, b := range [][]byte{nil, whole[:900], {0x1a, 0x45, 0xdf, 0xa3, 0, 0, 0, 0, 0}} {
		copied := bytes.Clone(b)
		if n := track.Mute(copied, []Span{{0, 9000}}); n != 0 || !bytes.Equal(copied, b) {
			t.Errorf("%d bytes cut short: %d frames changed", len(b), n)
		}
		if s, _ := track.ADTS(nil, b, 0); s != nil {
			t.Errorf("a stream from %d bytes", len(b))
		}
	}
}
