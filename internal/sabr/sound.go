package sabr

import (
	"slices"
	"strings"
)

// SetOnSound registers what runs each time a session has a whole new piece of sound. It runs on the session's pump,
// so it must not wait.
func (st *Store) SetOnSound(f func(s *Session, seq int)) {
	st.mu.Lock()
	st.onSound = f
	st.mu.Unlock()
}

func (s *Session) soundDone(seq int) {
	s.store.mu.Lock()
	f := s.store.onSound
	s.store.mu.Unlock()
	if f != nil {
		f(s, seq)
	}
}

// PlainSound says whether the session's sound is AAC-LC of a video that is not a live.
func (s *Session) PlainSound() bool {
	if s.Audio == nil || !strings.Contains(s.Audio.MimeType, "mp4a.40.2") {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.info.Broadcast
}

// Captions lists the caption tracks YouTube named with the video.
func (s *Session) Captions() []Caption {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info.Captions
}

// Sound returns a piece of sound already here, the one before it when it is still here too, each to Release, and
// the track's init. Unlike Media it neither waits nor counts as the client asking for it.
func (s *Session) Sound(seq int) (init []byte, seg, before *Segment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tracks[audioTrack]
	if t == nil || !t.inited {
		return nil, nil, nil
	}
	if seg = t.segs[seq]; seg == nil || !seg.done {
		return nil, nil, nil
	}
	seg.retain()
	if before = t.segs[seq-1]; before != nil && before.done {
		before.retain()
	} else {
		before = nil
	}
	return t.init, seg, before
}

// SoundAhead lists the pieces of sound already here that play from the player's position on, in order.
func (s *Session) SoundAhead() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tracks[audioTrack]
	if t == nil {
		return nil
	}
	var out []int
	for seq, seg := range t.segs {
		if seg.done && seg.EndMs() > s.playerMs {
			out = append(out, seq)
		}
	}
	slices.Sort(out)
	return out
}
