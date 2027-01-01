package mp4

import "encoding/binary"

// Sample is one sample of a fragmented track: where its bytes are in the segment, and when it plays in timescale
// ticks.
type Sample struct {
	At, Size     int
	Start, Ticks uint64
}

// Samples lists the samples of every movie fragment of seg, in order. ok is false when a fragment does not describe
// each of its samples in one run inside seg.
func Samples(seg []byte) (out []Sample, ok bool) {
	ok = true
	boxes(seg, 0, len(seg), func(top span) bool {
		if top.name == "moof" {
			out, ok = fragmentSamples(seg, top, out)
		}
		return ok
	})
	return out, ok && len(out) > 0
}

func fragmentSamples(b []byte, moof span, out []Sample) ([]Sample, bool) {
	tfhd, ok1 := path(b, moof, "traf", "tfhd")
	tfdt, ok2 := path(b, moof, "traf", "tfdt")
	trun, ok3 := path(b, moof, "traf", "trun")
	if !ok1 || !ok2 || !ok3 || tfhd.size < 16 || tfdt.size < 16 || trun.size < 16 {
		return nil, false
	}
	flags := binary.BigEndian.Uint32(b[tfhd.at+8:]) & 0xffffff
	if flags&0x1 != 0 {
		return nil, false
	}
	var ticks, size uint32
	p, end := tfhd.at+16, tfhd.at+tfhd.size
	for _, f := range []struct {
		bit  uint32
		into *uint32
	}{{0x2, new(uint32)}, {0x8, &ticks}, {0x10, &size}} {
		if flags&f.bit == 0 {
			continue
		}
		if p+4 > end {
			return nil, false
		}
		*f.into = binary.BigEndian.Uint32(b[p:])
		p += 4
	}
	start := uint64(binary.BigEndian.Uint32(b[tfdt.at+12:]))
	if b[tfdt.at+8] == 1 {
		if tfdt.size < 20 {
			return nil, false
		}
		start = binary.BigEndian.Uint64(b[tfdt.at+12:])
	}
	run := binary.BigEndian.Uint32(b[trun.at+8:]) & 0xffffff
	count := int(binary.BigEndian.Uint32(b[trun.at+12:]))
	q, end := trun.at+16, trun.at+trun.size
	if run&0x1 == 0 || q+4 > end {
		return nil, false
	}
	at := moof.at + int(int32(binary.BigEndian.Uint32(b[q:])))
	q += 4
	if run&0x4 != 0 {
		q += 4
	}
	stride := 0
	for _, bit := range []uint32{0x100, 0x200, 0x400, 0x800} {
		if run&bit != 0 {
			stride += 4
		}
	}
	if count <= 0 || count > (end-q)/max(stride, 1) && stride > 0 || at < 0 {
		return nil, false
	}
	for range count {
		s, f := Sample{At: at, Size: int(size), Start: start, Ticks: uint64(ticks)}, q
		if run&0x100 != 0 {
			s.Ticks = uint64(binary.BigEndian.Uint32(b[f:]))
			f += 4
		}
		if run&0x200 != 0 {
			s.Size = int(binary.BigEndian.Uint32(b[f:]))
		}
		if s.Size <= 0 || s.At > len(b)-s.Size || s.Ticks == 0 {
			return nil, false
		}
		out = append(out, s)
		at, start, q = at+s.Size, start+s.Ticks, q+stride
	}
	return out, true
}

// DecoderConfig is the codec setup of the first track of an init's moov, as its esds box carries it.
func DecoderConfig(init []byte) []byte {
	moov, ok := topLevel(init, "moov")
	if !ok {
		return nil
	}
	stsd, ok := path(init, moov, "trak", "mdia", "minf", "stbl", "stsd")
	if !ok {
		return nil
	}
	const entry, audioFields = 16, 36
	from := stsd.at + entry
	if from+audioFields > stsd.at+stsd.size {
		return nil
	}
	var esds span
	boxes(init, from+audioFields, stsd.at+stsd.size, func(c span) bool {
		if c.name == "esds" {
			esds = c
		}
		return esds.size == 0
	})
	if esds.size < 12 {
		return nil
	}
	return descriptor(init[esds.at+12 : esds.at+esds.size])
}

// descriptor walks the MPEG-4 descriptors down to the decoder specific info (tag 5).
func descriptor(b []byte) []byte {
	for len(b) >= 2 {
		tag, n, i := b[0], 0, 1
		for i < len(b) && i < 5 {
			c := b[i]
			n, i = n<<7|int(c&0x7f), i+1
			if c&0x80 == 0 {
				break
			}
		}
		if n > len(b)-i {
			return nil
		}
		body := b[i : i+n]
		skip := map[byte]int{3: 3, 4: 13}[tag]
		switch {
		case tag == 5:
			return body
		case skip > 0 && len(body) > skip:
			b = body[skip:]
		default:
			b = b[i+n:]
		}
	}
	return nil
}
