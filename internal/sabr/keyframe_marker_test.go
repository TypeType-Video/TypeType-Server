package sabr

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func box(kind string, body ...[]byte) []byte {
	data := bytes.Join(body, nil)
	out := binary.BigEndian.AppendUint32(nil, uint32(len(data)+boxHeader))
	return append(append(out, kind...), data...)
}

func nal(body ...byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)
}

func TestKeyFrameMarkersAreHiddenHoweverTheBytesArrive(t *testing.T) {
	lookalike := []byte{0, 0, 0, 9, 6, 6, 1}
	segment := func(payloadType byte) []byte {
		return bytes.Join([][]byte{
			box("moof", lookalike),
			box("mdat", nal(6, 5, 75), nal(0x65, 6, 6, 1), nal(6, payloadType, 1, 0xc4), nal(0x41, 6, 1), nal(9)),
			box("moof", lookalike),
			box("mdat", nal(0x41, 6), nal(6, payloadType, 1, 0xc4)),
		}, nil)
	}
	want := segment(seiReserved)
	for step := 1; step <= len(want); step++ {
		source, got := segment(seiRecoveryPoint), []byte{}
		var hider markerHider
		for from := 0; from < len(source); from += step {
			published := bytes.Clone(got)
			got = append(got, source[from:min(from+step, len(source))]...)
			hider.hide(got)
			if !bytes.HasPrefix(got, published) {
				t.Fatalf("step %d changed bytes already published", step)
			}
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("step %d: got %x, want %x", step, got, want)
		}
	}
}

func TestMarkerHiderLeavesUnknownBytesAlone(t *testing.T) {
	for _, data := range [][]byte{nil, {1, 2, 3}, make([]byte, 40), box("mdat"), bytes.Repeat([]byte{0xff}, 40)} {
		got := bytes.Clone(data)
		var hider markerHider
		hider.hide(got)
		if !bytes.Equal(got, data) {
			t.Fatalf("changed %x into %x", data, got)
		}
	}
}

func BenchmarkMarkerHider(b *testing.B) {
	data := box("mdat", bytes.Repeat(nal(make([]byte, 7000)...), 420))
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		var hider markerHider
		hider.hide(data)
	}
}
