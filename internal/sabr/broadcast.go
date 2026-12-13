package sabr

import (
	"net/url"
	"time"

	"typetype.dev/server/internal/mp4"
	"typetype.dev/server/internal/webm"
)

// A live broadcast plays over the live SABR protocol, while it runs and after it ended until YouTube has processed
// the recording (a post-live DVR): its streaming URL names the live broadcast, segments are numbered from 0, every
// one carries its own ftyp and moov, no init segment is ever sent and media headers have no duration. The session
// takes the init from the first segment of each track and times segments from their moof, so clients see the same
// init and media segments as for any video.

// liveSegmentMs is the segment length YouTube uses for lives; it only stands in for the last segment's length in
// the duration until that segment arrives.
const liveSegmentMs = 5000

// liveGapMs covers the frames a live can miss between two segments.
const liveGapMs = 250

// liveEdgeMs is the player time googlevideo sends to start a live at its head: YouTube answers with a seek there.
const liveEdgeMs = 1<<53 - 1

// seekToHead is the SABR seek source of YouTube's answer to a request at liveEdgeMs.
const seekToHead = 10

func broadcastURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Query().Get("source") == "yt_live_broadcast"
}

// liveMedia is what one live segment holds: its own header, then media from at, and the time that media plays.
type liveMedia struct {
	header, at     int
	startMs, endMs int64
}

// finishBroadcastLocked keeps the header of the first segment of the track as its init, retimes seg from its own
// media and moves that media to the front of its buffer (the buffer is freed from its first byte, so it cannot be
// resliced). False when seg is neither a fragmented MP4 nor a WebM segment.
func (s *Session) finishBroadcastLocked(t *track, seg *Segment) bool {
	m, ok := readLiveMedia(t.init, seg.data)
	if !ok {
		return false
	}
	if !t.inited {
		if m.header == 0 {
			return false
		}
		t.init, t.inited = append([]byte(nil), seg.data[:m.header]...), true
		s.notify()
	}
	seg.StartMs, seg.DurMs = m.startMs, m.endMs-m.startMs
	seg.data = seg.data[:copy(seg.data, seg.data[m.at:])]
	if s.atEdge {
		s.playerMs, s.atEdge = seg.StartMs, false
	}
	return true
}

func readLiveMedia(init, b []byte) (liveMedia, bool) {
	if c, ok := webm.FirstCluster(b); ok {
		return liveMedia{header: c.At, at: c.At, startMs: c.StartMs, endMs: c.EndMs}, true
	}
	frag, ok := mp4.FirstFragment(b)
	if !ok {
		return liveMedia{}, false
	}
	if init == nil {
		init = b[:frag.InitEnd]
	}
	scale, ok := mp4.Timescale(init)
	if !ok || scale == 0 {
		return liveMedia{}, false
	}
	return liveMedia{header: int(frag.InitEnd), at: int(frag.At), startMs: ticksMs(frag.Start, uint64(scale)),
		endMs: ticksMs(frag.Start+frag.Ticks, uint64(scale))}, true
}

// ticksMs converts a time on a live's clock, which YouTube sometimes counts in nanoseconds since the live began: the
// seconds go first, a plain product would overflow.
func ticksMs(ticks, scale uint64) int64 {
	if scale == 0 {
		return 0
	}
	return int64(ticks/scale*1000 + ticks%scale*1000/scale)
}

// noteLiveHead reads the live metadata part: the newest segment and when it starts, and the seekable range. A
// recording ends at that segment; a running live keeps growing.
func (s *Session) noteLiveHead(data []byte, postLive bool) {
	head, headMs := int(varintField(data, 3)), int64(varintField(data, 4))
	if head <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if head > s.liveHead {
		s.liveHeadAt = time.Now()
	}
	s.liveHead, s.liveHeadMs, s.liveEndMs = head, headMs, headMs+liveSegmentMs
	s.seekableStartMs = ticksMs(varintField(data, 12), varintField(data, 13))
	s.seekableEndMs = ticksMs(varintField(data, 14), varintField(data, 15))
	if s.seekableEndMs <= 0 || s.seekableEndMs > headMs {
		s.seekableEndMs = max(s.seekableStartMs, headMs-liveEdgeLagMs)
	}
	if postLive {
		for _, t := range s.tracks {
			if t != nil {
				t.endSeq = head
			}
		}
	}
}

// noteServerSeek follows YouTube to the head of a live the session asked to start at its edge.
func (s *Session) noteServerSeek(data []byte) {
	ticks, scale, source := varintField(data, 1), varintField(data, 2), varintField(data, 3)
	if source != seekToHead || scale == 0 {
		return
	}
	s.mu.Lock()
	if s.atEdge {
		s.playerMs, s.atEdge = ticksMs(ticks, scale), false
		s.notify()
	}
	s.mu.Unlock()
}
