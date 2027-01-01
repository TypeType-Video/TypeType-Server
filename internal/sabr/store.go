package sabr

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/netguard"
)

// Store owns every playback session: lookup by id, the shared googlevideo client, and what they may hold in memory.
type Store struct {
	token  *Token
	media  *http.Client
	idle   time.Duration
	budget int64

	mu       sync.Mutex
	sessions map[string]*Session
	prewarm  map[string]prewarmed
	taken    map[string]prewarmed
	onHold   func(reason, videoID string, atMs int64)
	onBlock  func(ctx context.Context, videoID string, err error) bool
	onRound  func(videoID string, t RoundTiming)
	onSound  func(s *Session, seq int)
}

type prewarmed struct {
	id    string
	start int64
	at    time.Time
}

type Options struct {
	TokenURL string
	ProxyURL string
	// Idle is how long a silent session keeps its media before it falls asleep.
	Idle        time.Duration
	BudgetBytes int64
}

func NewStore(o Options) *Store {
	tr := &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:   true,
		HTTP2:               netguard.Liveness(),
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		ReadBufferSize:      64 << 10,
	}
	if o.ProxyURL != "" {
		if u, err := url.Parse(o.ProxyURL); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	st := &Store{token: NewToken(o.TokenURL), media: &http.Client{Transport: tr},
		idle: o.Idle, budget: o.BudgetBytes, sessions: map[string]*Session{}, prewarm: map[string]prewarmed{}, taken: map[string]prewarmed{}}
	go st.sweep()
	return st
}

func (st *Store) Token() *Token { return st.token }

func newID() string {
	b := make([]byte, 18)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Create starts a session and its pump at startMs.
func (st *Store) Create(info *Info, videoID, userID string, video, audio *Format, startMs int64, audioOnly bool, gen int64) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	// Copies: pointers into info would keep every format of the video in memory while the session sleeps.
	v, a := *video, *audio
	video, audio = &v, &a
	s := &Session{ID: newID(), VideoID: videoID, UserID: userID, Video: video, Audio: audio, AudioOnly: audioOnly,
		store: st, info: info, gen: gen, playerMs: max(0, startMs), changed: make(chan struct{}), wake: make(chan struct{}, 1),
		ctx: ctx, pumping: true, cancel: cancel, lastUsed: time.Now(), born: time.Now()}
	s.source = func(ctx context.Context) (*Info, error) { return st.token.Info(ctx, videoID) }
	s.tracks[videoTrack], s.tracks[audioTrack] = newTrack(video), newTrack(audio)
	if info.Broadcast {
		s.tracks[videoTrack].gapMs, s.tracks[audioTrack].gapMs = liveGapMs, liveGapMs
		s.atEdge = info.RunningLive() && startMs <= 0
	}
	st.mu.Lock()
	st.sessions[s.ID] = s
	st.mu.Unlock()
	go s.run(ctx)
	return s
}

func (st *Store) Lookup(id string) *Session {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.sessions[id]
}

func (st *Store) Release(s *Session) {
	st.mu.Lock()
	if st.sessions[s.ID] == s {
		delete(st.sessions, s.ID)
	}
	st.mu.Unlock()
	s.cancel()
	s.mu.Lock()
	s.released = true
	s.dropMediaLocked()
	s.notify()
	s.mu.Unlock()
}

// Replace lets s go once the client moved to the session that took over: released at once, a request still on its way
// would find no session, and the player would take its playback for lost.
func (st *Store) Replace(s *Session) {
	s.mu.Lock()
	s.replaced = true
	s.mu.Unlock()
}

// Remember keeps a prewarmed session for the create that follows it.
func (st *Store) Remember(key string, s *Session, start int64) {
	st.mu.Lock()
	st.prewarm[key] = prewarmed{id: s.ID, start: start, at: time.Now()}
	st.mu.Unlock()
}

// Claim records a session a create opened by itself under key: a prewarm for the same playback that comes after it, a
// click sent while the player already starts, joins it instead of opening the video a second time.
func (st *Store) Claim(key string, s *Session, start int64) {
	st.mu.Lock()
	st.taken[key] = prewarmed{id: s.ID, start: start, at: time.Now()}
	st.mu.Unlock()
}

// HasPrewarmed reports a prewarmed session waiting under key.
func (st *Store) HasPrewarmed(key string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	_, ok := st.prewarm[key]
	return ok
}

// PrewarmedFor lists the keys prewarmed for a user's video, to tell why a create found none of them.
func (st *Store) PrewarmedFor(user, video string) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	var keys []string
	for k := range st.prewarm {
		if strings.HasPrefix(k, user+"|"+video+"|") {
			keys = append(keys, k)
		}
	}
	return keys
}

// PeekPrewarmed is the prewarmed session under key, left waiting for the create that takes it, or the one a create
// took moments ago: a prewarm that arrives after the player already started still joins it.
func (st *Store) PeekPrewarmed(key string) (*Session, int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.prewarm[key]
	if !ok {
		if p, ok = st.taken[key]; !ok {
			return nil, 0
		}
	}
	return st.sessions[p.id], p.start
}

func (st *Store) TakePrewarmed(key string) (*Session, int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	p, ok := st.prewarm[key]
	if !ok {
		return nil, 0
	}
	delete(st.prewarm, key)
	st.taken[key] = prewarmed{id: p.id, start: p.start, at: time.Now()}
	s := st.sessions[p.id]
	if s == nil {
		return nil, 0
	}
	return s, p.start
}

func lastUsed(s *Session) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastUsed
}

// unclaimedIdle is how long a session prepared on hover and never taken by a create may sit unused once its
// prewarm entry expired. Measured on the VPS on 2026-11-26: a third of the prepared sessions are never played, and
// kept as long as a played session they held about half of the media budget.
const unclaimedIdle = 30 * time.Second

// failedFor is how long a failed session stays for its client to read the failure.
const failedFor = 4 * time.Minute

func (st *Store) sweep() {
	for range time.Tick(5 * time.Second) {
		st.sweepOnce()
	}
}

// sweepOnce forgets the sessions nobody can come back to (prepared and never taken, replaced, failed, silent for
// hours), puts the silent ones to sleep, then brings what is left back under the byte budget.
func (st *Store) sweepOnce() {
	st.mu.Lock()
	all := make([]*Session, 0, len(st.sessions))
	for _, s := range st.sessions {
		all = append(all, s)
	}
	unclaimed, prepared := map[string]bool{}, map[string]bool{}
	for k, p := range st.prewarm {
		if time.Since(p.at) > time.Minute {
			delete(st.prewarm, k)
			unclaimed[p.id] = true
		}
	}
	for k, p := range st.taken {
		if time.Since(p.at) > time.Minute {
			delete(st.taken, k)
		}
	}
	for _, p := range st.taken {
		delete(unclaimed, p.id)
	}
	for _, p := range st.prewarm {
		delete(unclaimed, p.id)
		prepared[p.id] = true
	}
	st.mu.Unlock()
	used := make(map[*Session]time.Time, len(all))
	kept := all[:0]
	for _, s := range all {
		s.mu.Lock()
		used[s] = s.lastUsed
		replaced, failed := s.replaced, s.failKind != ""
		s.mu.Unlock()
		silent := time.Since(used[s])
		if silent > forgetAfter || unclaimed[s.ID] && silent > unclaimedIdle || replaced && silent > playingWithin ||
			failed && silent > failedFor {
			st.Release(s)
			continue
		}
		if silent > st.idle {
			s.sleep()
		}
		kept = append(kept, s)
	}
	trimSpare(len(kept))
	sort.Slice(kept, func(i, j int) bool { return used[kept[i]].Before(used[kept[j]]) })
	st.forgetOldest(kept)
	st.fitBudget(kept, prepared)
}

// forgetOldest releases the sessions silent for longest while all of them hold more than recordBudget besides media.
func (st *Store) forgetOldest(bySilence []*Session) {
	var total int64
	sizes := make([]int64, len(bySilence))
	for i, s := range bySilence {
		s.mu.Lock()
		sizes[i] = s.recordLocked()
		s.mu.Unlock()
		total += sizes[i]
	}
	for i, s := range bySilence {
		if total <= recordBudget || time.Since(lastUsed(s)) <= playingWithin {
			return
		}
		st.Release(s)
		total -= sizes[i]
	}
}

// fitBudget brings the media of all sessions under the byte budget: those nobody plays fall asleep first, then the
// playing ones keep only their lead window. The prepared ones come last: they weigh little, live a minute at most, and
// one that sleeps makes its viewer wait at the click.
func (st *Store) fitBudget(bySilence []*Session, prepared map[string]bool) {
	if st.budget <= 0 {
		return
	}
	var total int64
	for _, s := range bySilence {
		total += s.heldBytes()
	}
	for _, free := range []func(*Session){
		func(s *Session) {
			if !prepared[s.ID] && time.Since(lastUsed(s)) > playingWithin {
				s.sleep()
			}
		},
		func(s *Session) {
			s.mu.Lock()
			s.trimAheadLocked()
			s.mu.Unlock()
		},
		func(s *Session) {
			if prepared[s.ID] {
				s.sleep()
			}
		},
	} {
		for _, s := range bySilence {
			if total <= st.budget {
				return
			}
			before := s.heldBytes()
			free(s)
			total -= before - s.heldBytes()
		}
	}
}

func (s *Session) heldBytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bytes
}

// trimAheadLocked keeps only the lead window when memory is short: the client asks again for anything dropped.
func (s *Session) trimAheadLocked() {
	ceiling := s.playerMs + leadMs
	for _, t := range s.tracks {
		for k, sg := range t.segs {
			if sg.StartMs > ceiling {
				t.bytes -= int64(len(sg.data))
				s.bytes -= int64(len(sg.data))
				delete(t.segs, k)
				sg.Release()
			}
		}
	}
	s.evictLocked()
}
