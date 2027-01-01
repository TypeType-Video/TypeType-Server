package aac

// Stream reads and silences the sound of segments that may carry a picture too. Times are on the clock of the segment.
type Stream interface {
	ADTS(out, segment []byte, fromMs int64) (stream []byte, startMs int64)
	Mute(segment []byte, spans []Span) int
}

// NewStream reads the sound of an HLS rendition: MP4 segments when it has an init, MPEG-TS otherwise.
func NewStream(init []byte) (Stream, bool) {
	if len(init) == 0 {
		return transport{}, true
	}
	return NewTrack(init)
}

// transport is the AAC-LC sound of an MPEG-TS segment.
type transport struct{}

const (
	tsPacket  = 188
	tsSync    = 0x47
	ptsPerMs  = 90
	pesHeader = 9
)

// run is where a stretch of the sound sits in the segment.
type run struct{ from, at, n int }

type tsFrame struct {
	at, size   int
	config     Config
	start, end int64
}

// sound pulls the audio stream out of its packets and lists its frames. ok is false for anything but whole ADTS
// frames of plain AAC-LC.
func (transport) sound(segment []byte) (es []byte, runs []run, frames []tsFrame, ok bool) {
	if len(segment) == 0 || len(segment)%tsPacket != 0 {
		return nil, nil, nil, false
	}
	pid, clocks := -1, map[int]int64{}
	for at := 0; at < len(segment); at += tsPacket {
		p := segment[at : at+tsPacket]
		if p[0] != tsSync {
			return nil, nil, nil, false
		}
		i := 4
		if p[3]&0x20 != 0 {
			i += 1 + int(p[4])
		}
		if p[3]&0x10 == 0 || i >= tsPacket {
			continue
		}
		id := int(p[1]&0x1f)<<8 | int(p[2])
		if p[1]&0x40 != 0 {
			pts, size, audio := pesClock(p[i:])
			if !audio || pid >= 0 && id != pid {
				continue
			}
			pid, i = id, i+size
			if i > tsPacket {
				return nil, nil, nil, false
			}
			clocks[len(es)] = pts
		}
		if id != pid || i == tsPacket {
			continue
		}
		runs = append(runs, run{len(es), at + i, tsPacket - i})
		es = append(es, p[i:]...)
	}
	frames, ok = tsFrames(es, clocks)
	return es, runs, frames, ok
}

// pesClock reads the start of a PES packet: its time and the size of its header. audio is false for another stream, or
// one without a time.
func pesClock(b []byte) (pts int64, size int, audio bool) {
	if len(b) < pesHeader+5 || b[0] != 0 || b[1] != 0 || b[2] != 1 || b[3]&0xe0 != 0xc0 || b[7]&0x80 == 0 {
		return 0, 0, false
	}
	t := b[pesHeader:]
	pts = int64(t[0]>>1&7)<<30 | int64(t[1])<<22 | int64(t[2]>>1)<<15 | int64(t[3])<<7 | int64(t[4]>>1)
	return pts, pesHeader + int(b[8]), true
}

func tsFrames(es []byte, clocks map[int]int64) ([]tsFrame, bool) {
	var out []tsFrame
	var base, ticks int64
	for at := 0; at < len(es); {
		c, size, ok := frameAt(es[at:])
		if !ok {
			return nil, false
		}
		if pts, here := clocks[at]; here {
			base, ticks = pts, 0
		}
		rate := sampleRates[c.rate]
		f := tsFrame{at: at + adtsHeader, size: size - adtsHeader, config: c}
		f.start = (base + ticks*1024*ptsPerMs*1000/rate) / ptsPerMs
		ticks++
		f.end = (base + ticks*1024*ptsPerMs*1000/rate) / ptsPerMs
		out = append(out, f)
		at += size
	}
	return out, len(out) > 0
}

// frameAt reads an ADTS header that has no checksum, which silence would break.
func frameAt(b []byte) (c Config, size int, ok bool) {
	if len(b) < adtsHeader || b[0] != 0xff || b[1]&0xf7 != 0xf1 || b[2]>>6 != lowComplexity-1 || b[6]&3 != 0 {
		return Config{}, 0, false
	}
	c = Config{rate: b[2] >> 2 & 15, channels: b[2]&1<<2 | b[3]>>6}
	size = int(b[3]&3)<<11 | int(b[4])<<3 | int(b[5])>>5
	return c, size, int(c.rate) < len(sampleRates) && (c.channels == 1 || c.channels == 2) && size > adtsHeader && size <= len(b)
}

func (t transport) ADTS(out, segment []byte, fromMs int64) (stream []byte, startMs int64) {
	es, _, frames, ok := t.sound(segment)
	if !ok {
		return nil, 0
	}
	first := true
	for _, f := range frames {
		if f.end <= fromMs {
			continue
		}
		if first {
			first, startMs = false, f.start
		}
		out = append(out, es[f.at-adtsHeader:f.at+f.size]...)
	}
	return out, startMs
}

func (t transport) Mute(segment []byte, spans []Span) int {
	es, runs, frames, ok := t.sound(segment)
	if !ok {
		return 0
	}
	n := 0
	for _, f := range frames {
		for _, span := range spans {
			if f.start < span.EndMs && 2*f.end-f.start > span.StartMs {
				f.config.Silence(es[f.at : f.at+f.size])
				n++
				break
			}
		}
	}
	if n > 0 {
		for _, r := range runs {
			copy(segment[r.at:r.at+r.n], es[r.from:])
		}
	}
	return n
}
