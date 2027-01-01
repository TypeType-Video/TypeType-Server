// Package aac turns AAC frames into silence of the same size, and into a stream any decoder reads on its own.
package aac

// Config is what a track says of its AAC-LC frames.
type Config struct {
	rate     byte
	channels byte
}

const lowComplexity = 2

// ParseConfig reads an AudioSpecificConfig. Only plain AAC-LC in mono or stereo is known here: ok is false for
// anything else.
func ParseConfig(b []byte) (Config, bool) {
	if len(b) < 2 {
		return Config{}, false
	}
	c := Config{rate: b[0]&7<<1 | b[1]>>7, channels: b[1] >> 3 & 15}
	return c, b[0]>>3 == lowComplexity && c.rate < 13 && (c.channels == 1 || c.channels == 2)
}

const (
	adtsHeader   = 7
	maxADTSFrame = 1<<13 - 1 - adtsHeader
)

// AppendADTS adds frame to an ADTS stream.
func (c Config) AppendADTS(out, frame []byte) []byte {
	n := len(frame) + adtsHeader
	out = append(out, 0xff, 0xf1, (lowComplexity-1)<<6|c.rate<<2|c.channels>>2, c.channels<<6|byte(n>>11), byte(n>>3),
		byte(n)<<5|0x1f, 0xfc)
	return append(out, frame...)
}

type bits struct {
	b []byte
	n int
}

func (w *bits) put(v uint32, n int) {
	for i := n - 1; i >= 0; i-- {
		if v>>i&1 != 0 {
			w.b[w.n>>3] |= 0x80 >> (w.n & 7)
		}
		w.n++
	}
}

const (
	pairElement   = 1
	fillElement   = 6
	endElement    = 7
	fillByte      = 0xa5
	maxShortFill  = 14
	maxFill       = 269
	channelStream = 11 // ics_info of one long window with no band in it
)

// Silence overwrites frame with a silent one of exactly the same size, so nothing that describes the frame around it
// has to change. The room left is filled the way encoders pad a constant bitrate. A frame too short to hold even
// that is left alone: it is silent already.
func (c Config) Silence(frame []byte) {
	need := 3 + 4 + 8 + channelStream + 3
	if c.channels == 2 {
		need = 3 + 4 + 1 + channelStream + 2 + 2*(8+3)
	}
	left := len(frame)*8 - need - 3
	if left < 0 {
		return
	}
	clear(frame)
	w := &bits{b: frame}
	if c.channels == 2 {
		w.put(pairElement, 3)
		w.put(1, 5)
	}
	w.n = need
	for left >= 7 {
		n, size := min(maxShortFill, (left-7)/8), 7
		if left >= 15+8*(maxShortFill+1) {
			n, size = min(maxFill, (left-15)/8), 15
		}
		w.put(fillElement, 3)
		if size == 15 {
			w.put(15, 4)
			w.put(uint32(n-maxShortFill), 8)
		} else {
			w.put(uint32(n), 4)
		}
		for i := range n {
			if i == 0 {
				w.put(0, 8)
				continue
			}
			w.put(fillByte, 8)
		}
		left -= size + 8*n
	}
	w.put(endElement, 3)
}

var sampleRates = [...]int64{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

// DurationMs is how long an ADTS stream plays. ok is false when it is not one.
func DurationMs(stream []byte) (ms int64, ok bool) {
	var frames, rate int64
	for at := 0; at < len(stream); frames++ {
		h := stream[at:]
		if len(h) < adtsHeader || h[0] != 0xff || h[1]&0xf6 != 0xf0 || int(h[2]>>2&15) >= len(sampleRates) {
			return 0, false
		}
		size := int(h[3]&3)<<11 | int(h[4])<<3 | int(h[5])>>5
		if size < adtsHeader || size > len(h) {
			return 0, false
		}
		rate = sampleRates[h[2]>>2&15]
		at += size
	}
	return frames * 1024 * 1000 / max(rate, 1), frames > 0
}
