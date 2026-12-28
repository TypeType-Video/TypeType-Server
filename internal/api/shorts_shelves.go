package api

import (
	"context"
	"sync"
	"time"

	"typetype.dev/server/internal/recent"
	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

const (
	shelfTTL      = 12 * time.Hour
	shelfKept     = 7 * 24 * time.Hour
	shelfInMemory = 20 * time.Minute
	shelfRetry    = 2 * time.Minute
	shelvesKept   = 600
	asksPerHour   = 240
	asksAtOnce    = 4
	// The feed of a channel is a small file made to be read often, and several come together.
	feedsPerHour = 1200
	// The search serves people first: YouTube turns an exit away when too much is asked of it.
	searchesPerHour = 60
	// What follows the Shorts of a channel is liked by fewer people than a subject, for as many requests.
	nextPerHour = 60
	// The interests of one person are many and shared by few: with so many Shorts of the week, the hashtag waits until
	// they have been seen.
	enoughThisWeek = 15
	firstPage      = "first"
	feedsAtOnce    = 8
	nextAtOnce     = 2
	// drawnSubjects is how many subjects a page explores besides the liked ones.
	drawnSubjects = 12
	// A shelf with fewer than shelfLow Shorts left for someone gets another page, shelfDeepest Shorts at most.
	shelfLow     = 10
	shelfDeepest = 216
	// fewShorts is what a page waits for rather than showing the same handful.
	fewShorts       = 60
	shelvesPatience = 5 * time.Second
)

// shelf is the Shorts of one subject or one channel, their titles already read.
type shelf struct {
	shorts []recommend.ShortCandidate
	until  time.Time
	stale  bool
	deeper bool
}

// storedShelf outlives its time: what was found last week is better than nothing while YouTube refuses.
type storedShelf struct {
	Until int64               `json:"u"`
	Items []youtube.VideoItem `json:"i"`
	Next  string              `json:"n"`
}

// shortsShelves are the Shorts anyone may be shown. A subject is asked once for everyone, whoever likes it, so the
// requests grow with the subjects and not with the people.
type shortsShelves struct {
	s       *Server
	read    *recent.Memory[string, shelf]
	mu      sync.Mutex
	hour    time.Time
	asked   [budgets]int
	loading map[string]chan struct{}
	foundAt time.Time
	// YouTube turns an exit away from its search long before the rest: each source rests alone.
	resting [sources]time.Time
}

func newShortsShelves(s *Server) *shortsShelves {
	return &shortsShelves{s: s, read: recent.New[string, shelf](shelvesKept), loading: map[string]chan struct{}{}}
}

func shelfKey(name string) string { return publicCacheKey("shorts-shelf", name) }

// readShelf leaves out a Short whose title says nothing, or only hashtags: nobody's taste could tell it from another.
func readShelf(items []youtube.VideoItem, from recommend.Source, subject string, gain func(rank int) float64) []recommend.ShortCandidate {
	out := make([]recommend.ShortCandidate, 0, len(items))
	for i, v := range items {
		if recommend.Nameless(v.Title) {
			continue
		}
		if id := store.VideoID(v.URL); id != "" {
			v.URL = "https://www.youtube.com/shorts/" + id
		}
		v.IsShortFormContent = true
		out = append(out, recommend.NewShortCandidate(v, from, subject, gain(i)))
	}
	return out
}

func subjectGain(rank int) float64 { return 1 / (1 + float64(rank)/10) }

func playedGain(int) float64 { return foundGain }

func (b *shortsShelves) keep(name string, stored storedShelf) shelf {
	from, subject, gain := recommend.Exploration, name, subjectGain
	switch {
	case isChannel(name):
		// What a channel shows is judged by its titles: the channel itself is already known to be liked.
		subject = ""
	case isNext(name):
		from, subject, gain = recommend.Neighbour, "", playedGain
	}
	l := shelf{shorts: readShelf(stored.Items, from, subject, gain), until: time.Now().Add(shelfInMemory),
		stale: time.Now().UnixMilli() > stored.Until, deeper: stored.Next != "" && len(stored.Items) < shelfDeepest}
	b.read.Put(name, l)
	return l
}

// at gives a shelf from memory or from the cache; one never filled is stale and empty.
func (b *shortsShelves) at(ctx context.Context, name string) shelf {
	if l, ok := b.read.Get(name); ok && time.Now().Before(l.until) {
		return l
	}
	if stored, ok := b.stored(ctx, name); ok {
		return b.keep(name, stored)
	}
	return shelf{stale: true}
}

func (b *shortsShelves) stored(ctx context.Context, name string) (storedShelf, bool) {
	var stored storedShelf
	raw, ok, err := b.s.Cache.Get(ctx, shelfKey(name))
	return stored, err == nil && ok && unpack(raw, &stored)
}

// fill has YouTube asked in the background for a shelf, or for more of it, once at a time.
func (b *shortsShelves) fill(name string, more bool) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if done, ok := b.loading[name]; ok {
		return done
	}
	done := make(chan struct{})
	b.loading[name] = done
	go func() {
		defer func() {
			b.mu.Lock()
			delete(b.loading, name)
			b.mu.Unlock()
			close(done)
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		before, _ := b.stored(ctx, name)
		after, ok := b.load(ctx, name, before, more)
		if !ok {
			// The page after this one does not insist.
			l := b.keep(name, before)
			l.until, l.stale, l.deeper = time.Now().Add(shelfRetry), false, false
			b.read.Put(name, l)
			return
		}
		if raw, err := pack(after); err == nil {
			b.s.Cache.Set(ctx, shelfKey(name), raw, shelfKept)
		}
		b.keep(name, after)
	}()
	return done
}
