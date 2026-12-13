// Package webm reads just enough of a live WebM segment to split its header from its media and to time it.
package webm

const (
	idEBML            = 0x1A45DFA3
	idSegment         = 0x18538067
	idInfo            = 0x1549A966
	idTimestampScale  = 0x2AD7B1
	idTracks          = 0x1654AE6B
	idTrackEntry      = 0xAE
	idDefaultDuration = 0x23E383
	idCluster         = 0x1F43B675
	idTimestamp       = 0xE7
	idSimpleBlock     = 0xA3
)

const defaultScaleNs = 1_000_000

// Cluster is the media of a live segment: where it begins in the segment, which is also where the header ends, and
// the time it plays.
type Cluster struct {
	At      int
	StartMs int64
	EndMs   int64
}

type element struct {
	id       uint32
	at       int
	from, to int
}

// next reads the element at p. One without a known size, as live segments have, runs to the end of its parent.
func next(b []byte, p, end int) (element, bool) {
	id, n := vint(b[p:end], 4, true)
	if n == 0 {
		return element{}, false
	}
	size, m := vint(b[p+n:end], 8, false)
	if m == 0 {
		return element{}, false
	}
	e := element{id: uint32(id), at: p, from: p + n + m, to: end}
	if size != 1<<(7*m)-1 {
		if size > uint64(end-e.from) {
			return element{}, false
		}
		e.to = e.from + int(size)
	}
	return e, true
}

func vint(b []byte, limit int, marker bool) (uint64, int) {
	if len(b) == 0 {
		return 0, 0
	}
	n := 1
	for n <= limit && b[0]&(0x80>>(n-1)) == 0 {
		n++
	}
	if n > limit || n > len(b) {
		return 0, 0
	}
	v := uint64(b[0])
	if !marker {
		v &= 0x80>>(n-1) - 1
	}
	for _, c := range b[1:n] {
		v = v<<8 | uint64(c)
	}
	return v, n
}

func number(b []byte) uint64 {
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v
}

// FirstCluster reads a segment that carries its own header; false when it is not one, or is cut.
func FirstCluster(b []byte) (Cluster, bool) {
	head, ok := next(b, 0, len(b))
	if !ok || head.id != idEBML || head.to >= len(b) {
		return Cluster{}, false
	}
	seg, ok := next(b, head.to, len(b))
	if !ok || seg.id != idSegment {
		return Cluster{}, false
	}
	scale, frame := uint64(defaultScaleNs), uint64(0)
	for p := seg.from; p < seg.to; {
		e, ok := next(b, p, seg.to)
		if !ok {
			return Cluster{}, false
		}
		switch e.id {
		case idInfo:
			if v := find(b, e, idTimestampScale); v > 0 {
				scale = v
			}
		case idTracks:
			if t, ok := child(b, e, idTrackEntry); ok {
				frame = find(b, t, idDefaultDuration)
			}
		case idCluster:
			return timed(b, e, scale, frame)
		}
		p = e.to
	}
	return Cluster{}, false
}

func timed(b []byte, c element, scale, frame uint64) (Cluster, bool) {
	var base, last uint64
	blocks := 0
	for p := c.from; p < c.to; {
		e, ok := next(b, p, c.to)
		if !ok {
			return Cluster{}, false
		}
		switch e.id {
		case idTimestamp:
			base = number(b[e.from:e.to])
		case idSimpleBlock:
			_, n := vint(b[e.from:e.to], 8, false)
			if n == 0 || e.to-e.from < n+2 {
				return Cluster{}, false
			}
			last = max(last, number(b[e.from+n:e.from+n+2]))
			blocks++
		}
		p = e.to
	}
	if blocks == 0 {
		return Cluster{}, false
	}
	start := base * scale
	return Cluster{At: c.at, StartMs: int64(start / 1e6), EndMs: int64((start + last*scale + frame) / 1e6)}, true
}

func child(b []byte, parent element, id uint32) (element, bool) {
	for p := parent.from; p < parent.to; {
		e, ok := next(b, p, parent.to)
		if !ok {
			break
		}
		if e.id == id {
			return e, true
		}
		p = e.to
	}
	return element{}, false
}

func find(b []byte, parent element, id uint32) uint64 {
	e, ok := child(b, parent, id)
	if !ok {
		return 0
	}
	return number(b[e.from:e.to])
}
