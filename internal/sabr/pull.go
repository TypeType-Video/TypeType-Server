package sabr

import (
	"context"
	"slices"
	"time"
)

// SegTime is where one segment starts and how long it lasts.
type SegTime struct{ StartMs, DurMs int64 }

// Index times every segment of itag, for a manifest written up front: the init's timeline when it lists them all,
// else the indexed times of segments already fetched and the average over the format's approximate duration
// elsewhere, each unknown one starting where the previous ends. It waits for the init and the segment count, which
// come with the first response, and is nil if that does not arrive in time.
func (s *Session) Index(ctx context.Context, itag int, timeout time.Duration) []SegTime {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		t := s.trackFor(itag)
		if t == nil {
			s.mu.Unlock()
			return nil
		}
		s.useLocked()
		if exact := t.exactTimes(); exact != nil {
			out := slices.Clone(exact)
			s.mu.Unlock()
			return out
		}
		if n := t.endSeq; n > 0 && t.inited {
			avg := max(t.f.DurationMs.Int()/int64(n), 1)
			out := make([]SegTime, n)
			next := int64(0)
			for i := range out {
				if sg := t.segs[i+1]; sg != nil && sg.done && sg.DurMs > 0 {
					out[i] = SegTime{sg.StartMs, sg.DurMs}
				} else {
					out[i] = SegTime{next, avg}
				}
				next = out[i].StartMs + out[i].DurMs
			}
			s.mu.Unlock()
			return out
		}
		ch, failed := s.changed, s.failKind != ""
		s.mu.Unlock()
		if failed {
			return nil
		}
		s.poke()
		select {
		case <-ch:
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// Pull makes a segment request the player position, for clients that only fetch segments (an HLS player): the
// pump then fetches ahead of it and evicts behind it as it would for a player that reports its position.
func (s *Session) Pull(itag, seq int) {
	s.mu.Lock()
	t := s.trackFor(itag)
	if t == nil {
		s.mu.Unlock()
		return
	}
	at, ok := t.estimate(seq)
	if !ok && t.endSeq > 0 {
		at, ok = int64(seq-1)*t.f.DurationMs.Int()/int64(t.endSeq), true
	}
	gen, audioOnly := s.gen, s.AudioOnly
	s.mu.Unlock()
	if ok {
		s.SetPosition(gen, at, audioOnly)
	}
}

// pullEvery is how often a segment request that still waits takes the position back. After a seek, Kodi finishes
// the requests it had sent for the other track, and each of those moves the position to where it played before.
var pullEvery = 3 * time.Second

// PullMedia is Pull then Media, for clients that only fetch segments: the request takes the position back every
// pullEvery while it waits, until the segment comes, the session fails or timeout passes.
func (s *Session) PullMedia(ctx context.Context, itag, seq int, timeout time.Duration) (*Segment, bool) {
	end := time.Now().Add(timeout)
	for {
		s.Pull(itag, seq)
		left := time.Until(end)
		seg, ok := s.Media(ctx, itag, seq, min(pullEvery, left))
		if ok || left <= pullEvery || ctx.Err() != nil {
			return seg, ok
		}
		if kind, _ := s.Failure(); kind != "" {
			return nil, false
		}
	}
}

// TrackState is what SabrSessionStateHandler reports per track.
type TrackState struct {
	MaxSegment, EndSegment int
	BufferedEndMs          int64
}

func (s *Session) TrackState(itag int) TrackState {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.trackFor(itag)
	if t == nil {
		return TrackState{}
	}
	st := TrackState{EndSegment: t.endSeq}
	for k, sg := range t.segs {
		if sg.done && k > st.MaxSegment {
			st.MaxSegment = k
		}
	}
	st.BufferedEndMs, _, _ = t.coveredFrom(s.playerMs)
	return st
}

// Requests is how many requests the pump sent upstream.
func (s *Session) Requests() int64 { return s.requests.Load() }

// Served is how many media segments YouTube sent. A session YouTube no longer serves still gets answers: they carry
// protection 1 and ask for a reload, without any media.
func (s *Session) Served() int64 { return s.served.Load() }

// Complete is true once every active track holds its last segment.
func (s *Session) Complete() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, i := range s.activeTracks() {
		t := s.tracks[i]
		if t == nil || t.endSeq == 0 {
			return false
		}
		if last := t.segs[t.endSeq]; last == nil || !last.done {
			return false
		}
	}
	return true
}

// FirstFrom waits until the session holds the first segment of itag starting at or after ms, and returns its sequence.
// The segment before it must be held too and start before ms, so a segment the estimates misplaced is never skipped.
// Past the last segment it returns the sequence after the last one.
func (s *Session) FirstFrom(ctx context.Context, itag int, ms int64, timeout time.Duration) (int, bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		t := s.trackFor(itag)
		if t == nil {
			s.mu.Unlock()
			return 0, false
		}
		s.useLocked()
		if seq, ok := t.firstFrom(ms); ok {
			s.mu.Unlock()
			return seq, true
		}
		ch := s.changed
		failed := s.failKind != ""
		s.mu.Unlock()
		if failed {
			return 0, false
		}
		s.poke()
		select {
		case <-ch:
		case <-deadline.C:
			return 0, false
		case <-ctx.Done():
			return 0, false
		}
	}
}

func (t *track) firstFrom(ms int64) (int, bool) {
	best := 0
	for k, sg := range t.segs {
		if sg.done && sg.StartMs >= ms && (best == 0 || k < best) {
			best = k
		}
	}
	if best == 1 {
		return 1, true
	}
	if best > 1 {
		prev := t.segs[best-1]
		return best, prev != nil && prev.done && prev.StartMs < ms
	}
	if last := t.segs[t.endSeq]; t.endSeq > 0 && last != nil && last.done && last.StartMs < ms {
		return t.endSeq + 1, true
	}
	return 0, false
}
