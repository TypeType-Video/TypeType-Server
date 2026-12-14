package sabr

import (
	"bytes"
	"context"
	"errors"
	"time"
)

// A session nobody asks anything for is not over: a paused player has its buffer and stays silent. It falls asleep,
// which frees its media and stops its requests to YouTube, and keeps what lets it go on: its id, its formats, its
// generation and where it plays. The next request of the client wakes it up.

const (
	// playingWithin is how recently a client must have asked a session something for it to count as playing. A
	// client on a slow link asks every few seconds.
	playingWithin = 30 * time.Second
	// forgetAfter is how long a silent session can still be resumed, about as long as YouTube's URLs live.
	forgetAfter = 6 * time.Hour
	// recordBudget bounds what all sessions hold apart from their media, mostly the segment index of long videos.
	recordBudget = 64 << 20
	// recordBytes is what a sleeping session holds without its segment index, its parked pump included.
	recordBytes = 12 << 10
)

// InfoSource answers the playback info a session goes on with after a sleep.
type InfoSource func(ctx context.Context) (*Info, error)

// ResumeWith replaces the shared token session as the source of the info a waking session plays with.
func (s *Session) ResumeWith(source InfoSource) {
	s.mu.Lock()
	s.source = source
	s.mu.Unlock()
}

// sleep frees the media of the session and parks its pump until a client asks for it again.
func (s *Session) sleep() {
	s.mu.Lock()
	abort := s.abortRequest
	if s.asleep || s.released {
		s.mu.Unlock()
		return
	}
	s.asleep, s.demandMs = true, 0
	for _, t := range s.tracks {
		if t != nil {
			t.remember(s.playerMs)
		}
	}
	s.dropMediaLocked()
	s.notify()
	s.mu.Unlock()
	if abort != nil {
		abort()
	}
}

// useLocked records that a client asked the session something, and wakes it up.
func (s *Session) useLocked() {
	s.lastUsed = time.Now()
	if s.asleep {
		s.asleep, s.waking = false, true
		s.poke()
	}
}

// remember keeps when the segment playing at ms plays, and when the track ends, once the segments are dropped: the
// client still holds addresses of segments around there.
func (t *track) remember(ms int64) {
	if last := t.segs[t.endSeq]; last != nil && last.done {
		t.endMs = last.EndMs()
	}
	seg := t.covering(ms)
	for _, other := range t.segs {
		if seg == nil && other.done {
			seg = other
		}
	}
	if seg != nil {
		t.mark = Segment{Seq: seg.Seq, StartMs: seg.StartMs, DurMs: seg.DurMs}
	}
}

// forgetMarks drops the remembered segments: after a jump they would misplace the ones asked next.
func (s *Session) forgetMarks() {
	for _, t := range s.tracks {
		if t != nil {
			t.mark = Segment{}
		}
	}
}

// end is when the last segment of the track ends, once it was fetched.
func (t *track) end() (int64, bool) {
	if last := t.segs[t.endSeq]; t.endSeq > 0 && last != nil && last.done {
		return last.EndMs(), true
	}
	return t.endMs, t.endMs > 0
}

// rest parks the pump while the session sleeps, then renews its playback info: YouTube's URL may have expired since,
// or belong to an exit the server left. False when the session is over.
func (s *Session) rest(ctx context.Context) bool {
	for {
		s.mu.Lock()
		asleep := s.asleep
		s.mu.Unlock()
		if !asleep {
			break
		}
		select {
		case <-ctx.Done():
			return false
		case <-s.wake:
		}
	}
	s.mu.Lock()
	source := s.source
	s.mu.Unlock()
	var next *Info
	err := errors.New("no playback info to resume with")
	if source != nil {
		next, err = source(ctx)
	}
	if ctx.Err() != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waking = false
	if err == nil && !s.resumesOnLocked(next) {
		err = errors.New("YouTube changed the formats of the video")
	}
	if err != nil {
		s.failKind, s.failMsg = FailSessionChanged, "resume: "+err.Error()
		s.notify()
		return false
	}
	if next != s.origin {
		s.info, s.origin = next, next
	}
	s.seekPending, s.liveHeadAt = true, time.Now()
	return true
}

// resumesOnLocked says whether next still serves the very files the client has already buffered a part of.
func (s *Session) resumesOnLocked(next *Info) bool {
	if next == s.origin {
		return true
	}
	if next.Broadcast != s.info.Broadcast {
		return false
	}
	return next.serves(s.Audio) && (s.AudioOnly || next.serves(s.Video))
}

func (in *Info) serves(f *Format) bool {
	want := formatID(f)
	for i := range in.Formats {
		g := &in.Formats[i]
		if g.Itag == f.Itag && (in.Broadcast || bytes.Equal(formatID(g), want)) {
			return true
		}
	}
	return false
}

func (s *Session) recordLocked() int64 {
	n := int64(recordBytes)
	for _, t := range s.tracks {
		if t != nil {
			n += int64(len(t.init) + 16*len(t.times))
		}
	}
	return n
}
