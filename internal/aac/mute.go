package aac

import "typetype.dev/server/internal/mp4"

// Span is a stretch of a track, in milliseconds on its own clock.
type Span struct{ StartMs, EndMs int64 }

// Track reads the pieces of one AAC track cut into MP4 segments.
type Track struct {
	config Config
	scale  uint64
}

// NewTrack reads a track's init. ok is false when its sound is not plain AAC-LC.
func NewTrack(init []byte) (Track, bool) {
	scale, ok1 := mp4.Timescale(init)
	c, ok2 := ParseConfig(mp4.DecoderConfig(init))
	return Track{config: c, scale: uint64(scale)}, ok1 && ok2 && scale > 0
}

func (t Track) ms(ticks uint64) int64 { return int64(ticks/t.scale*1000 + ticks%t.scale*1000/t.scale) }

// ADTS is the sound of segment from fromMs on, as a stream that plays on its own, and when it starts. nil when the
// segment cannot be read.
func (t Track) ADTS(out, segment []byte, fromMs int64) (stream []byte, startMs int64) {
	samples, ok := mp4.Samples(segment)
	if !ok {
		return nil, 0
	}
	first := true
	for _, s := range samples {
		if t.ms(s.Start+s.Ticks) <= fromMs {
			continue
		}
		if s.Size > maxADTSFrame {
			return nil, 0
		}
		if first {
			first, startMs = false, t.ms(s.Start)
		}
		out = t.config.AppendADTS(out, segment[s.At:s.At+s.Size])
	}
	return out, startMs
}

// Mute silences spans in segment, in place and without moving a byte. A frame only fades out what the one before
// it started, so the frame right before a span goes silent with it. It returns how many frames it changed.
func (t Track) Mute(segment []byte, spans []Span) int {
	samples, ok := mp4.Samples(segment)
	if !ok {
		return 0
	}
	n := 0
	for _, s := range samples {
		from, to := t.ms(s.Start), t.ms(s.Start+2*s.Ticks)
		for _, span := range spans {
			if from < span.EndMs && to > span.StartMs {
				t.config.Silence(segment[s.At : s.At+s.Size])
				n++
				break
			}
		}
	}
	return n
}
