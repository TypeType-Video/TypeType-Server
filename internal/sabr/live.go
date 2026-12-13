package sabr

import "time"

const (
	// liveEdgeLagMs is how far behind its newest segment a live starts when YouTube does not say where to: it only
	// serves finished segments, and a few have to be there for the player to go on while the next one is made.
	liveEdgeLagMs = 4 * liveSegmentMs
	// liveOverAfter is how long a live may go without a new segment before it counts as over.
	liveOverAfter = time.Minute
)

// LiveWindow is what the player needs to know of a running live: its newest segment, and the range it can seek in.
// The target latency before the end of that range is where YouTube starts a live, so a player that aims there lands on
// the first segment it receives, and not on segments so new that playing them would stall.
type LiveWindow struct {
	Active          bool  `json:"active"`
	PostLiveDvr     bool  `json:"postLiveDvr"`
	HeadSequence    int   `json:"headSequence"`
	HeadTimeMs      int64 `json:"headTimeMs"`
	SeekableStartMs int64 `json:"seekableStartMs"`
	SeekableEndMs   int64 `json:"seekableEndMs"`
	AtLiveEdge      bool  `json:"atLiveEdge"`
	TargetLatencyMs int64 `json:"targetLatencyMs"`
}

// Live describes the live the session plays, nil for a video, a recording or before YouTube told where the head is.
func (s *Session) Live() *LiveWindow {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.info.RunningLive() || s.liveHead == 0 {
		return nil
	}
	return &LiveWindow{Active: !s.liveOver, PostLiveDvr: s.liveOver, HeadSequence: s.liveHead, HeadTimeMs: s.liveHeadMs, SeekableStartMs: s.seekableStartMs,
		SeekableEndMs: min(s.seekableEndMs+liveSegmentMs, s.liveHeadMs), AtLiveEdge: s.playerMs >= s.seekableEndMs-2*liveSegmentMs, TargetLatencyMs: liveSegmentMs}
}

// RunningLive says whether the session is a live still on air, which plays from its edge and has no end.
func (in *Info) RunningLive() bool { return in.Broadcast && !in.PostLive }

func (s *Session) RunningLive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info.RunningLive()
}

// StartMs is where the session starts: the asked point, or a little behind the head for a live asked from zero.
func (s *Session) StartMs(asked int64) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.info.RunningLive() || asked > 0 {
		return asked
	}
	return s.playerMs
}

// waitsForHeadLocked says whether the next segment does not exist yet. A live that stays silent too long is over:
// its tracks end at the last segment it made.
func (s *Session) waitsForHeadLocked(in *Info, reqMs int64) bool {
	if !in.RunningLive() || s.liveHead == 0 || reqMs < s.liveHeadMs {
		return false
	}
	if time.Since(s.liveHeadAt) > liveOverAfter {
		s.endBroadcastLocked()
	}
	return true
}

func (s *Session) endBroadcastLocked() {
	s.liveOver = true
	for _, t := range s.tracks {
		for seq, seg := range t.segs {
			if seg.done && seq > t.endSeq {
				t.endSeq = seq
			}
		}
	}
	s.notify()
}
