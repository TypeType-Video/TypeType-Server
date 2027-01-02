package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"sync"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

// recPools is HomeRecommendationPoolResolver: a pool lives an hour in the cache and a day as a stale copy; a miss
// serves the stale copy or a fast pool from the cached subscription feed while the full pool builds in the background.
type recPools struct {
	s        *Server
	mu       sync.Mutex
	building map[string]chan struct{}
	// decoded spares decoding the pool, a few hundred KB, on every home or Shorts page.
	decoded decodedValues[*recommend.Pool]
}

const (
	poolTTL      = time.Hour
	poolStaleTTL = 3 * 24 * time.Hour
)

func newRecPools(s *Server) *recPools {
	return &recPools{s: s, building: map[string]chan struct{}{}}
}

func poolKey(user string, svc int, shorts bool) string {
	mode := "FULL"
	if shorts {
		mode = "SHORTS"
	}
	sum := sha256.Sum256([]byte("go1:" + user + ":" + strconv.Itoa(svc) + ":" + mode + ":false"))
	return "recommendations:home:" + hex.EncodeToString(sum[:])
}

func (p *recPools) read(ctx context.Context, key string) (*recommend.Pool, bool) {
	v, ok, _ := p.s.Cache.Get(ctx, key)
	if !ok {
		return nil, false
	}
	pool, ok := p.decoded.decode(key, v)
	return pool, ok && pool != nil
}

func tag(vs []youtube.VideoItem, src recommend.Source, svc int) []recommend.Tagged {
	out := make([]recommend.Tagged, 0, len(vs))
	for _, v := range vs {
		if recommend.ServiceID(v.URL) == svc {
			out = append(out, recommend.Tagged{Video: v, Source: src})
		}
	}
	return out
}

// subscriptionVideos is the user's current feed snapshot; full waits up to ten seconds for a first build, which
// only ever runs in the background.
func (p *recPools) subscriptionVideos(user string, limit int, full bool) []youtube.VideoItem {
	f := p.s.feeds
	cur := f.await(context.Background(), user)
	if cur == nil && full {
		select {
		case <-f.refresh(user):
		case <-time.After(10 * time.Second):
		}
		f.mu.Lock()
		cur = f.current[user]
		f.mu.Unlock()
	}
	if cur == nil {
		return nil
	}
	out := make([]youtube.VideoItem, min(limit, len(cur.videos)))
	for i := range out {
		out[i] = *cur.videos[i].VideoItem
	}
	return out
}

const (
	discoveryPerHome = 160
	// firstPoolWait is how long a first visit waits for its own page before it gets what is at hand.
	firstPoolWait = 2500 * time.Millisecond
	// quickPoolWait is how long what is at hand may take, when even the popular videos have to be asked for.
	quickPoolWait = 5 * time.Second
	// poorPoolTTL is for a pool built while YouTube refused to say what is beside the videos watched.
	poorPoolTTL  = 10 * time.Minute
	enoughStarts = 4
)

// build makes the pool of a home page, and how long it may serve. A full one waits for the subscription feed and may ask
// for neighbours nobody brought yet; the other answers at once from what is already here.
func (p *recPools) build(ctx context.Context, pr *recommend.Profile, sig *signals, user string, svc int, intent recommend.Intent, full, shorts bool) (recommend.Pool, time.Duration) {
	pr = pr.Copy()
	if shorts {
		return p.buildShorts(ctx, pr, sig, user, svc, intent, full)
	}
	limit, asks, starts := 60, 0, sig.starts
	if sig.noMusic {
		starts = p.startsWithoutMusic(ctx, starts)
	}
	var channels []string
	if full {
		limit, asks = 240, asksPerHome
		channels = recommend.WatchedChannels(starts, pr.Subscriptions, watchedChannelsMax)
	}
	turn := homeTurn(time.Now())
	seeds := recommend.Seeds(starts, sig.favorites, nil, seedsPerHome, turn)
	var near, known []recommend.Neighbours
	var wg sync.WaitGroup
	wg.Go(func() { near = p.neighbours(ctx, seeds, svc, asks) })
	wg.Go(func() { known = p.latestOf(ctx, channels, svc, false) })
	subs := tag(p.subscriptionVideos(user, limit, full), recommend.Subscription, svc)
	wg.Wait()
	feed := make([]youtube.VideoItem, len(subs))
	for i, t := range subs {
		feed[i] = t.Video
		pr.Subscriptions[t.Video.UploaderURL] = true
	}
	if all := recommend.Seeds(starts, sig.favorites, feed, seedsPerHome, turn); len(all) > len(seeds) {
		near = append(near, p.neighbours(ctx, all[len(seeds):], svc, max(0, asks-len(seeds)))...)
		seeds = all
	}
	ttl := poolTTL
	if len(near) < min(enoughStarts, len(seeds)) {
		ttl = poorPoolTTL
	}
	near = append(near, known...)
	lists, found := [][]youtube.VideoItem{feed}, 0
	for _, n := range near {
		lists, found = append(lists, n.Videos), found+len(n.Videos)
	}
	var popular []youtube.VideoItem
	if found < discoveryPerHome {
		popular, _ = p.s.trending(ctx, svc)
		lists = append(lists, popular)
	}
	p.markWatched(ctx, pr, user, lists...)
	if sig.noMusic {
		p.markMusic(ctx, pr, lists...)
	}
	disc := recommend.Discover(pr, sig.history, near, popular, discoveryPerHome, time.Now())
	return recommend.BuildPool(pr, subs, disc, intent, time.Now()), ttl
}

func (p *recPools) neighbours(ctx context.Context, seeds []recommend.Seed, svc, asks int) []recommend.Neighbours {
	if svc != 0 {
		return p.s.providerNeighbours(ctx, svc, seeds)
	}
	videos, _ := p.s.neighboursOf(ctx, seeds, asks)
	return videos
}

// homeTurn changes with each new pool, so its older starting points change too.
func homeTurn(now time.Time) int64 { return now.Unix() / int64(poolTTL.Seconds()) }

// store keeps a pool for ttl, and longer as the copy served while the next one is built.
func (p *recPools) store(ctx context.Context, key string, pool recommend.Pool, ttl time.Duration) {
	raw, err := pack(pool)
	if err != nil {
		return
	}
	p.s.Cache.Set(ctx, key, raw, ttl)
	p.s.Cache.Set(ctx, key+":stale", raw, poolStaleTTL)
}

// prepare builds a full pool in the background, once at a time for a user; the channel closes when it is kept.
func (p *recPools) prepare(key string, build func(context.Context) (recommend.Pool, time.Duration)) <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if done, ok := p.building[key]; ok {
		return done
	}
	done := make(chan struct{})
	p.building[key] = done
	go func() {
		defer func() {
			p.mu.Lock()
			delete(p.building, key)
			p.mu.Unlock()
			close(done)
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		pool, ttl := build(ctx)
		p.store(ctx, key, pool, ttl)
	}()
	return done
}

// resolve gives the pool of a page; without one, not even an old one, it waits patience for the first to be built.
func (p *recPools) resolve(r *http.Request, user string, svc int, intent recommend.Intent, shorts bool, patience time.Duration) (*recommend.Pool, error) {
	key := poolKey(user, svc, shorts)
	if pool, ok := p.read(r.Context(), key); ok {
		return pool, nil
	}
	pr, sig, err := p.profile(r, user, svc)
	if err != nil {
		return nil, err
	}
	done := p.prepare(key, func(ctx context.Context) (recommend.Pool, time.Duration) {
		return p.build(ctx, pr, sig, user, svc, intent, true, shorts)
	})
	if pool, ok := p.read(r.Context(), key+":stale"); ok {
		return pool, nil
	}
	select {
	case <-done:
		if pool, ok := p.read(r.Context(), key); ok {
			return pool, nil
		}
	case <-time.After(patience):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	ctx, cancel := context.WithTimeout(r.Context(), quickPoolWait)
	defer cancel()
	pool, _ := p.build(ctx, pr, sig, user, svc, intent, false, shorts)
	return &pool, nil
}

func (p *recPools) invalidate(ctx context.Context, user string) {
	for _, svc := range []int{0, 5, 6} {
		for _, shorts := range []bool{false, true} {
			k := poolKey(user, svc, shorts)
			p.s.Cache.Delete(ctx, k)
			p.s.Cache.Delete(ctx, k+":stale")
		}
	}
}

// renewHome has the home pools built again, the old ones serving until then.
func (p *recPools) renewHome(ctx context.Context, user string) {
	for _, svc := range []int{0, 5, 6} {
		p.s.Cache.Delete(ctx, poolKey(user, svc, false))
	}
}

// forgetHomes drops the pages prepared for users whose history or account is gone.
func (s *Server) forgetHomes(ctx context.Context, users ...string) {
	for _, user := range users {
		s.recs.invalidate(ctx, user)
		if s.rec != nil {
			s.rec.home.ForgetAll(ctx, user)
		}
	}
}
