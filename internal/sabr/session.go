package sabr

import (
	"context"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Segment is one media segment as YouTube numbered it. data is written once by the pump, then only read, so
// handlers send it without copying.
type Segment struct {
	Seq     int
	StartMs int64
	DurMs   int64
	data    []byte
	done    bool
	lost    bool
	heap    bool
	refs    atomic.Int32
	cleanup runtime.Cleanup
	armed   bool
}

func (s *Segment) EndMs() int64 { return s.StartMs + s.DurMs }
func (s *Segment) Data() []byte { return s.data }

type track struct {
	f      *Format
	init   []byte
	inited bool
	times  []SegTime
	segs   map[int]*Segment
	live   map[int]*Segment
	endSeq int
	// endMs and mark stand in for the last segment and the one that played, dropped while the session slept.
	endMs int64
	mark  Segment
	bytes int64
	// gapMs is the hole this track may have between two segments: a live can miss a frame or two there.
	gapMs int64
}

func newTrack(f *Format) *track {
	return &track{f: f, segs: map[int]*Segment{}, live: map[int]*Segment{}}
}

// boundaryMs absorbs the rounding of segment times to whole milliseconds: one segment may end a millisecond or
// two before the next one starts, and a client resuming at the first end must land on the next.
const boundaryMs = 20

// covering returns the finished segment that plays at ms, if cached, or the one right after the hole ms falls in.
func (t *track) covering(ms int64) *Segment {
	var best *Segment
	for _, s := range t.segs {
		if s.done && s.StartMs <= ms+boundaryMs && ms < s.EndMs() && (best == nil || s.Seq > best.Seq) {
			best = s
		}
	}
	if best != nil || t.gapMs == 0 {
		return best
	}
	for _, s := range t.segs {
		if s.done && s.StartMs > ms && s.StartMs <= ms+t.gapMs && (best == nil || s.Seq < best.Seq) {
			best = s
		}
	}
	return best
}

// coveredFrom is where the contiguous run of finished segments playing from ms ends (ms itself when nothing
// plays there), and the sequence range of that run.
func (t *track) coveredFrom(ms int64) (end int64, first, last int) {
	s := t.covering(ms)
	if s == nil {
		return ms, 0, 0
	}
	first, last, end = s.Seq, s.Seq, s.EndMs()
	for {
		n := t.segs[last+1]
		if n == nil || !n.done {
			return end, first, last
		}
		last, end = n.Seq, n.EndMs()
	}
}

// bufferedRun is the run of finished segments the pump reports at ms: the one playing there, else the one ending
// right at ms. Audio and video segments end at different times, so the pump may ask from where one track's
// segment ends; leaving that segment out makes YouTube send it again instead of the next one, and so does a seek of a
// live into the hole after it.
func (t *track) bufferedRun(ms int64) (end int64, first, last int, ok bool) {
	for _, at := range []int64{ms, ms - 1, ms - t.gapMs} {
		if at >= 0 && t.covering(at) != nil {
			end, first, last = t.coveredFrom(at)
			return end, first, last, true
		}
	}
	return ms, 0, 0, false
}

func (t *track) atEnd(ms int64) bool {
	end, ok := t.end()
	return ok && ms >= end
}

// Failure kinds, matching SabrFailureKind.
const (
	FailUpstreamRefused = "upstream_refused"
	FailSessionChanged  = "provider_session_changed"
	FailUpstreamTimeout = "upstream_timeout"
	FailContentMissing  = "content_unavailable"
	FailVideoBlocked    = "video_blocked"
	FailUnknown         = "unknown"
)

// Session is one playback: the chosen formats, the generation the client plays, where it plays, and the segments
// the pump fetched around that point.
type Session struct {
	ID        string
	VideoID   string
	UserID    string
	Video     *Format
	Audio     *Format
	AudioOnly bool

	store  *Store
	mu     sync.Mutex
	info   *Info
	source InfoSource
	asleep bool
	waking bool
	// pumping says a pump runs, on ctx: it ends when the session falls asleep.
	pumping bool
	ctx     context.Context
	// replaced says another session took over: this one only answers what the client had already asked it.
	replaced bool
	gen      int64
	// playerMs is where the client plays; demandMs a later point a window or segment request waits for.
	playerMs        int64
	demandMs        int64
	seekPending     bool
	tracks          [2]*track
	changed         chan struct{}
	failKind        string
	failMsg         string
	lastUsed        time.Time
	born            time.Time
	cancel          context.CancelFunc
	abortRequest    context.CancelFunc
	wake            chan struct{}
	bytes           int64
	atEdge          bool
	liveHead        int
	liveHeadMs      int64
	liveEndMs       int64
	seekableStartMs int64
	seekableEndMs   int64
	liveHeadAt      time.Time
	liveOver        bool
	released        bool
	readyOnce       bool
	requests        atomic.Int64
	firstRound      atomic.Pointer[RoundTiming]
	protection      atomic.Int32
	served          atomic.Int64
}

const (
	videoTrack = 0
	audioTrack = 1
)

func (s *Session) Generation() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
}

func (s *Session) PlayerMs() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.playerMs
}

// Failure is the terminal failure, if any.
func (s *Session) Failure() (kind, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failKind, s.failMsg
}

// notify wakes every waiter; callers hold s.mu.
func (s *Session) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Session) poke() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Fail ends the session with a failure kind; waiters wake up and the pump stops.
func (s *Session) Fail(kind, msg string) { s.fail(kind, msg) }

func (s *Session) fail(kind, msg string) {
	s.mu.Lock()
	first := s.failKind == ""
	if first {
		s.failKind, s.failMsg = kind, msg
	}
	s.notify()
	s.mu.Unlock()
	if first && (kind == FailUpstreamRefused || kind == FailSessionChanged) {
		s.store.hold("sabr_"+kind, s.VideoID, s.UserID, s.PlayerMs())
	}
}

// SetPosition records where the client plays, for the generation it plays. A jump to a point the cache does not
// cover (a seek the client handles by moving its window) cuts the request in flight at once instead of letting it
// finish downloading media nobody will watch.
func (s *Session) SetPosition(gen, playerMs int64, audioOnly bool) {
	var abort context.CancelFunc
	s.mu.Lock()
	if gen == s.gen {
		playerMs = max(0, playerMs)
		jumped := playerMs < s.playerMs-backBufferMs || playerMs > s.playerMs+2*leadMs
		s.playerMs = playerMs
		s.AudioOnly = audioOnly
		s.useLocked()
		if jumped && s.tracks[audioTrack].covering(playerMs) == nil {
			s.demandMs, s.seekPending, abort = 0, true, s.abortRequest
			s.forgetMarks()
		}
	}
	s.mu.Unlock()
	if abort != nil {
		abort()
	}
	s.poke()
}

// SeekTo moves the session to a new generation at playerMs. Cached segments stay: a seek back into them is served
// at once. The request in flight is dropped unless it already feeds the target.
func (s *Session) SeekTo(playerMs int64, audioOnly bool) int64 {
	s.mu.Lock()
	s.gen++
	s.playerMs, s.demandMs, s.AudioOnly = max(0, playerMs), 0, audioOnly
	s.seekPending, s.atEdge = true, false
	s.forgetMarks()
	s.useLocked()
	gen := s.gen
	abort := s.abortRequest
	s.notify()
	s.mu.Unlock()
	if abort != nil {
		abort()
	}
	s.poke()
	return gen
}

func (s *Session) activeTracks() []int {
	if s.AudioOnly {
		return []int{audioTrack}
	}
	return []int{videoTrack, audioTrack}
}

// Init waits for the initialization segment of itag.
func (s *Session) Init(ctx context.Context, itag int, timeout time.Duration) ([]byte, bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		s.mu.Lock()
		t := s.trackFor(itag)
		if t == nil {
			s.mu.Unlock()
			return nil, false
		}
		if t.inited {
			b := t.init
			s.mu.Unlock()
			return b, true
		}
		s.useLocked()
		ch := s.changed
		failed := s.failKind != ""
		s.mu.Unlock()
		if failed {
			return nil, false
		}
		select {
		case <-ch:
		case <-deadline.C:
			return nil, false
		case <-ctx.Done():
			return nil, false
		}
	}
}

// trackFor finds the track of itag. An audio-only media (a voice reply) names its audio format in both slots, as
// the Kotlin server does, so an audio-only session looks at the audio track first.
func (s *Session) trackFor(itag int) *track {
	if s.AudioOnly {
		if t := s.tracks[audioTrack]; t != nil && t.f.Itag == itag {
			return t
		}
	}
	for _, t := range s.tracks {
		if t != nil && t.f.Itag == itag {
			return t
		}
	}
	return nil
}

// Media waits for segment seq of itag; when it is not cached it asks the pump for the time it should play at.
func (s *Session) Media(ctx context.Context, itag, seq int, timeout time.Duration) (*Segment, bool) {
	seg, _, ok := s.media(ctx, itag, seq, timeout, false)
	return seg, ok
}

func (s *Session) media(ctx context.Context, itag, seq int, timeout time.Duration, orLive bool) (*Segment, bool, bool) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	asked := false
	for {
		s.mu.Lock()
		t := s.trackFor(itag)
		if t == nil {
			s.mu.Unlock()
			return nil, false, false
		}
		if seg := t.segs[seq]; seg != nil && seg.done {
			seg.retain()
			s.useLocked()
			s.mu.Unlock()
			return seg, false, true
		}
		if seg := t.live[seq]; orLive && seg != nil {
			seg.retain()
			s.useLocked()
			s.mu.Unlock()
			return seg, true, true
		}
		s.useLocked()
		if !asked {
			asked = true
			if at, ok := t.estimate(seq); ok && at > s.playerMs {
				s.demandMs = at
			}
		}
		ch := s.changed
		failed := s.failKind != ""
		s.mu.Unlock()
		if failed {
			return nil, false, false
		}
		s.poke()
		select {
		case <-ch:
		case <-deadline.C:
			return nil, false, false
		case <-ctx.Done():
			return nil, false, false
		}
	}
}

// estimate says when a sequence not yet fetched plays: from the init's timeline when it has one, else guessed from
// the nearest cached segment.
func (t *track) estimate(seq int) (int64, bool) {
	if exact := t.exactTimes(); seq >= 1 && seq <= len(exact) {
		return exact[seq-1].StartMs, true
	}
	keys := make([]int, 0, len(t.segs))
	for k, sg := range t.segs {
		if sg.done {
			keys = append(keys, k)
		}
	}
	ref := &t.mark
	if len(keys) > 0 {
		sort.Ints(keys)
		ref = t.segs[keys[min(sort.SearchInts(keys, seq), len(keys)-1)]]
	} else if ref.DurMs <= 0 {
		return 0, false
	}
	if ref.DurMs <= 0 {
		return ref.StartMs, true
	}
	return max(0, ref.StartMs+int64(seq-ref.Seq)*ref.DurMs), true
}

// DurationMs is the indexed end of both tracks when known, else the longest approximate duration.
func (s *Session) DurationMs() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.durationLocked()
}

func (s *Session) durationLocked() int64 {
	var ends []int64
	for _, t := range s.tracks {
		if end, ok := t.end(); ok {
			ends = append(ends, end)
		}
	}
	if len(ends) == 2 {
		return min(ends[0], ends[1])
	}
	if s.liveEndMs > 0 {
		return s.liveEndMs
	}
	return max(s.Video.DurationMs.Int(), s.Audio.DurationMs.Int(), s.info.DurationMs, 0)
}

// Wait blocks until the session changes or the timeout passes.
func (s *Session) Wait(ctx context.Context, timeout time.Duration) {
	s.mu.Lock()
	ch := s.changed
	s.mu.Unlock()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
	case <-ctx.Done():
	}
}

// Stats is what the state, position and preparing answers report.
type Stats struct {
	Generation  int64
	PlayerMs    int64
	ReaderHead  int64
	ReaderTail  int64
	CachedBytes int64
	FailKind    string
	FailMsg     string
	Demand      int64
}

func (s *Session) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{Generation: s.gen, PlayerMs: s.playerMs, CachedBytes: s.bytes, FailKind: s.failKind, FailMsg: s.failMsg, Demand: s.demandMs}
	head := int64(-1)
	tail := int64(-1)
	for _, i := range s.activeTracks() {
		t := s.tracks[i]
		end, _, _ := t.coveredFrom(s.playerMs)
		if head < 0 || end < head {
			head = end
		}
		for _, sg := range t.segs {
			if sg.done && (tail < 0 || sg.StartMs < tail) {
				tail = sg.StartMs
			}
		}
	}
	st.ReaderHead, st.ReaderTail = max(head, s.playerMs), max(tail, 0)
	return st
}

// RoundTiming is how the first request to googlevideo spent its time, in milliseconds from its start: the connection
// (reused or opened through the proxy), the TLS handshake, the first response byte and the end of the response, with
// the media parts it carried, the backoff YouTube asked for, whether it asked for a reload and whether the fallback
// server answered first.
type RoundTiming struct {
	Reused, Reload, Fallback                      bool
	ConnMs, TLSMs, FirstByteMs, DoneMs, BackoffMs int64
	Media, Round                                  int
}

// FirstRound is the timing of the session's first request, nil until it ends.
func (s *Session) FirstRound() *RoundTiming { return s.firstRound.Load() }

// SetOnFirstRound registers what runs when a session's first request to googlevideo ends.
func (st *Store) SetOnFirstRound(f func(videoID string, t RoundTiming)) {
	st.mu.Lock()
	st.onRound = f
	st.mu.Unlock()
}

func (s *Session) firstRoundDone(t *RoundTiming) {
	if t.Round == 0 {
		s.firstRound.Store(t)
	}
	s.store.mu.Lock()
	f := s.store.onRound
	s.store.mu.Unlock()
	if f != nil {
		f(s.VideoID, *t)
	}
}

// Age is how long ago the session was created.
func (s *Session) Age() time.Duration { return time.Since(s.born) }
