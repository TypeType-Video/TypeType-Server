package mp4

import (
	"encoding/binary"
	"testing"
)

func fullBox(kind string, version byte, flags uint32, body ...[]byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(version)<<24|flags)
	for _, b := range body {
		out = append(out, b...)
	}
	return box(kind, out)
}

func u32(v ...uint32) []byte {
	var out []byte
	for _, x := range v {
		out = binary.BigEndian.AppendUint32(out, x)
	}
	return out
}

func liveInit(timescale uint32) []byte {
	mdhd := fullBox("mdhd", 0, 0, u32(0, 0, timescale, 0, 0))
	moov := box("moov", box("trak", box("mdia", mdhd)))
	return append(box("ftyp", make([]byte, 16)), moov...)
}

func liveFragment(decode uint64, durations ...uint32) []byte {
	tfhd := fullBox("tfhd", 0, 0x20000, u32(1))
	tfdt := fullBox("tfdt", 1, 0, binary.BigEndian.AppendUint64(nil, decode))
	trun := fullBox("trun", 0, 0x301, u32(uint32(len(durations)), 0))
	for _, d := range durations {
		trun = append(trun, u32(d, 100)...)
	}
	binary.BigEndian.PutUint32(trun, uint32(len(trun)))
	moof := box("moof", box("traf", append(append(tfhd, tfdt...), trun...)))
	return append(moof, box("mdat", make([]byte, 32))...)
}

func TestFirstFragmentOfASelfInitializingSegment(t *testing.T) {
	init := liveInit(90000)
	seg := append(append(append([]byte{}, init...), box("emsg", make([]byte, 20))...), liveFragment(30000, 3000, 3000, 3000)...)
	frag, ok := FirstFragment(seg)
	if !ok {
		t.Fatal("no fragment found")
	}
	if want := int64(len(init) + 28); frag.At != want || frag.InitEnd != int64(len(init)) {
		t.Fatalf("moof at %d and init end %d, want %d and %d", frag.At, frag.InitEnd, want, len(init))
	}
	if frag.Start != 30000 || frag.Ticks != 9000 {
		t.Fatalf("got start %d ticks %d, want 30000 and 9000", frag.Start, frag.Ticks)
	}
	scale, ok := Timescale(seg[:len(init)])
	if !ok || scale != 90000 {
		t.Fatalf("timescale %d %v, want 90000", scale, ok)
	}
}

func TestFirstFragmentUsesTheDefaultSampleDuration(t *testing.T) {
	tfhd := fullBox("tfhd", 0, 0x8, u32(1, 1024))
	tfdt := fullBox("tfdt", 0, 0, u32(2048))
	trun := fullBox("trun", 0, 0x200, u32(4), u32(1, 2, 3, 4))
	seg := box("moof", box("traf", append(append(tfhd, tfdt...), trun...)))
	frag, ok := FirstFragment(seg)
	if !ok || frag.At != 0 || frag.InitEnd != 0 || frag.Start != 2048 || frag.Ticks != 4096 {
		t.Fatalf("got %+v %v, want start 2048 and 4096 ticks", frag, ok)
	}
}

func TestFirstFragmentRejectsCutBoxes(t *testing.T) {
	seg := liveFragment(0, 3000, 3000)
	for _, n := range []int{0, 7, 40, 70} {
		if _, ok := FirstFragment(seg[:n]); ok {
			t.Fatalf("a segment cut at %d bytes read as a fragment", n)
		}
	}
	if _, ok := Timescale(box("moov", box("trak", nil))); ok {
		t.Fatal("a moov without mdhd gave a timescale")
	}
}
