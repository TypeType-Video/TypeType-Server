package mp4

import "encoding/binary"

// Fragment is the first movie fragment of a self-initializing segment: where its init (ftyp and moov) ends, 0
// when it has none, where its moof box starts, and its decode time and duration in timescale ticks.
type Fragment struct {
	InitEnd int64
	At      int64
	Start   uint64
	Ticks   uint64
}

type span struct {
	at, size int
	name     string
}

func boxes(b []byte, from, to int, f func(span) bool) {
	for at := from; at+8 <= to; {
		size := int(binary.BigEndian.Uint32(b[at:]))
		if size == 1 && at+16 <= to {
			size = int(binary.BigEndian.Uint64(b[at+8:]))
		}
		if size < 8 || at+size > to {
			return
		}
		if !f(span{at, size, string(b[at+4 : at+8])}) {
			return
		}
		at += size
	}
}

func child(b []byte, parent span, name string) (span, bool) {
	var found span
	ok := false
	boxes(b, parent.at+8, parent.at+parent.size, func(c span) bool {
		if c.name == name {
			found, ok = c, true
		}
		return !ok
	})
	return found, ok
}

func path(b []byte, top span, names ...string) (span, bool) {
	cur := top
	for _, n := range names {
		next, ok := child(b, cur, n)
		if !ok {
			return span{}, false
		}
		cur = next
	}
	return cur, true
}

func topLevel(b []byte, name string) (span, bool) {
	var found span
	ok := false
	boxes(b, 0, len(b), func(c span) bool {
		if c.name == name {
			found, ok = c, true
		}
		return !ok
	})
	return found, ok
}

// Timescale is the media timescale of the first track of an init's moov.
func Timescale(init []byte) (uint32, bool) {
	moov, ok := topLevel(init, "moov")
	if !ok {
		return 0, false
	}
	mdhd, ok := path(init, moov, "trak", "mdia", "mdhd")
	if !ok {
		return 0, false
	}
	at := mdhd.at + 8
	if mdhd.size < 32 {
		return 0, false
	}
	if init[at] == 1 {
		if mdhd.size < 44 {
			return 0, false
		}
		return binary.BigEndian.Uint32(init[at+20:]), true
	}
	return binary.BigEndian.Uint32(init[at+12:]), true
}

// FirstFragment reads the first moof of seg: its offset, its tfdt decode time and the sum of its sample durations,
// and the end of the moov before it.
func FirstFragment(seg []byte) (Fragment, bool) {
	moof, ok := topLevel(seg, "moof")
	if !ok {
		return Fragment{}, false
	}
	frag := Fragment{At: int64(moof.at)}
	if moov, ok := topLevel(seg, "moov"); ok && moov.at < moof.at {
		frag.InitEnd = int64(moov.at + moov.size)
	}
	tfdt, ok := path(seg, moof, "traf", "tfdt")
	if !ok || tfdt.size < 16 {
		return Fragment{}, false
	}
	if seg[tfdt.at+8] == 1 {
		if tfdt.size < 20 {
			return Fragment{}, false
		}
		frag.Start = binary.BigEndian.Uint64(seg[tfdt.at+12:])
	} else {
		frag.Start = uint64(binary.BigEndian.Uint32(seg[tfdt.at+12:]))
	}
	ticks, ok := fragmentTicks(seg, moof)
	if !ok {
		return Fragment{}, false
	}
	frag.Ticks = ticks
	return frag, true
}

func fragmentTicks(b []byte, moof span) (uint64, bool) {
	tfhd, ok := path(b, moof, "traf", "tfhd")
	trun, ok2 := path(b, moof, "traf", "trun")
	if !ok || !ok2 || tfhd.size < 16 || trun.size < 16 {
		return 0, false
	}
	flags := binary.BigEndian.Uint32(b[tfhd.at+8:]) & 0xffffff
	p := tfhd.at + 16
	if flags&0x1 != 0 {
		p += 8
	}
	if flags&0x2 != 0 {
		p += 4
	}
	var fallback uint64
	if flags&0x8 != 0 {
		if p+4 > tfhd.at+tfhd.size {
			return 0, false
		}
		fallback = uint64(binary.BigEndian.Uint32(b[p:]))
	}
	end := trun.at + trun.size
	runFlags := binary.BigEndian.Uint32(b[trun.at+8:]) & 0xffffff
	count := int(binary.BigEndian.Uint32(b[trun.at+12:]))
	q := trun.at + 16
	if runFlags&0x1 != 0 {
		q += 4
	}
	if runFlags&0x4 != 0 {
		q += 4
	}
	stride := 0
	for _, bit := range []uint32{0x100, 0x200, 0x400, 0x800} {
		if runFlags&bit != 0 {
			stride += 4
		}
	}
	if q+count*stride > end {
		return 0, false
	}
	if runFlags&0x100 == 0 {
		return fallback * uint64(count), fallback > 0
	}
	var ticks uint64
	for range count {
		ticks += uint64(binary.BigEndian.Uint32(b[q:]))
		q += stride
	}
	return ticks, true
}
