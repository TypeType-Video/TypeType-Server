package recommend

import (
	"maps"
	"math/rand/v2"
	"sort"
	"strings"
	"time"

	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

type Video = youtube.VideoItem

type Source int

const (
	Subscription Source = iota
	Trending
	Theme
	Exploration
	Neighbour
)

type Intent int

const (
	IntentAuto Intent = iota
	IntentQuick
	IntentDeep
)

func ParseIntent(raw string) Intent {
	switch strings.ToLower(raw) {
	case "quick", "news", "rapid":
		return IntentQuick
	case "deep", "long", "focus":
		return IntentDeep
	}
	return IntentAuto
}

type Tagged struct {
	Video  Video
	Source Source
}

// Profile holds what HomeRecommendationUserSignalService loads; personalization stays off as in the Kotlin server.
// Hidden is the user's blocked-content filter, applied while the pool is built so pages are not left short.
type Profile struct {
	Seen, Subscriptions, Favorites, WatchLater map[string]bool
	Hidden                                     func(Video) bool
	Disliked                                   map[string]bool
	// ChannelTaste is, per channel, the liked videos minus the disliked ones.
	ChannelTaste map[string]int
}

// Copy lets two pools be built at once: each adds what it finds to its own copy.
func (p *Profile) Copy() *Profile {
	c := *p
	c.Seen, c.Subscriptions = maps.Clone(p.Seen), maps.Clone(p.Subscriptions)
	return &c
}

// A channel gains or loses weight with each like or dislike, up to tasteCap of them.
const (
	tasteCap     = 3
	likeBonus    = 0.1
	dislikeMalus = 0.25
)

func (p *Profile) taste(channel string) float64 {
	switch t := p.ChannelTaste[channel]; {
	case channel == "" || t == 0:
		return 0
	case t > 0:
		return likeBonus * float64(min(t, tasteCap))
	default:
		return -dislikeMalus * float64(min(-t, tasteCap))
	}
}

type Pool struct {
	Subscriptions []Video           `json:"subscriptions"`
	Discovery     []Video           `json:"discovery"`
	SourceByURL   map[string]Source `json:"sourceByUrl"`
}

func recency(uploaded int64, now time.Time) float64 {
	if uploaded <= 0 {
		return 0
	}
	hours := float64(max(0, now.UnixMilli()-uploaded)) / 3_600_000
	return 1 / (1 + hours/60)
}

func score(v Video, p *Profile, intent Intent, now time.Time) float64 {
	s := recency(v.Uploaded, now)
	if p.Subscriptions[v.UploaderURL] {
		s += 0.2
	}
	if p.Favorites[v.URL] {
		s += 0.15
	}
	if p.WatchLater[v.URL] {
		s += 0.08
	}
	s += p.taste(v.UploaderURL)
	if LiveLike(v.Title) {
		s -= 0.5
	}
	switch {
	case intent == IntentQuick && v.Duration >= 1 && v.Duration <= 600:
		s += 0.05
	case intent == IntentDeep && v.Duration >= 1200:
		s += 0.05
	}
	return s
}

type scored struct {
	video  Video
	score  float64
	source Source
}

// SeenKey is how Profile.Seen names a video, whichever address it was watched at.
func SeenKey(url string) string {
	if id := store.VideoID(url); id != "" {
		return id
	}
	return url
}

// aired is a live, or a video whose title reads like the recording of one.
func aired(v Video) bool {
	return v.IsLive || !v.IsShortFormContent && LiveLike(v.Title)
}

// drops is what never comes back: watched, disliked or blocked.
func (p *Profile) drops(v Video) bool {
	return p.Seen[SeenKey(v.URL)] || p.Disliked[v.URL] || p.Hidden != nil && p.Hidden(v)
}

func scoreAndFilter(cands []Tagged, p *Profile, intent Intent, now time.Time) []scored {
	order := []string{}
	by := map[string]scored{}
	for _, t := range cands {
		v := t.Video
		if v.URL == "" || aired(v) || p.drops(v) {
			continue
		}
		sc := scored{v, score(v, p, intent, now), t.Source}
		cur, ok := by[v.URL]
		if !ok {
			order = append(order, v.URL)
		}
		if !ok || sc.score > cur.score {
			by[v.URL] = sc
		}
	}
	out := make([]scored, 0, len(order))
	for _, u := range order {
		out = append(out, by[u])
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.video.Uploaded != b.video.Uploaded {
			return a.video.Uploaded > b.video.Uploaded
		}
		return a.video.URL < b.video.URL
	})
	return out
}

// BuildPool sorts the subscriptions and keeps discovery in the order it was ranked.
func BuildPool(p *Profile, subs, discovery []Tagged, intent Intent, now time.Time) Pool {
	pool := Pool{Subscriptions: []Video{}, Discovery: []Video{}, SourceByURL: map[string]Source{}}
	for _, x := range scoreAndFilter(subs, p, intent, now) {
		pool.Subscriptions = append(pool.Subscriptions, x.video)
		pool.SourceByURL[x.video.URL] = x.source
	}
	for _, t := range discovery {
		v := t.Video
		if _, taken := pool.SourceByURL[v.URL]; taken || v.URL == "" || aired(v) || p.drops(v) {
			continue
		}
		pool.Discovery = append(pool.Discovery, v)
		pool.SourceByURL[v.URL] = t.Source
	}
	return pool
}

// xorwow is kotlin.random.XorWowRandom, so a rotation seed carried in a cursor shuffles the same way on both servers.
type xorwow struct{ x, y, z, w, v, addend int32 }

func newXorWow(seed int64) *xorwow {
	s1, s2 := int32(seed), int32(seed>>32)
	r := &xorwow{x: s1, y: s2, v: ^s1, addend: (s1 << 10) ^ int32(uint32(s2)>>4)}
	for range 64 {
		r.next()
	}
	return r
}

func (r *xorwow) next() int32 {
	t := r.x
	t ^= int32(uint32(t) >> 2)
	r.x, r.y, r.z = r.y, r.z, r.w
	v0 := r.v
	r.w = v0
	t = (t ^ (t << 1)) ^ v0 ^ (v0 << 4)
	r.v = t
	r.addend += 362437
	return t + r.addend
}

func (r *xorwow) intn(n int32) int32 {
	if n&-n == n {
		bits := 0
		for m := n; m > 1; m >>= 1 {
			bits++
		}
		if bits == 0 {
			return 0
		}
		return int32(uint32(r.next()) >> (32 - bits))
	}
	for {
		b := int32(uint32(r.next()) >> 1)
		v := b % n
		if b-v+(n-1) >= 0 {
			return v
		}
	}
}

// rotationSpread is how far a video may move from its rank on one visit to the next.
const rotationSpread = 14

func rotate(src []Video, seed int64) []Video {
	if len(src) <= 1 {
		return src
	}
	rnd := rand.New(rand.NewPCG(uint64(seed), 0x5EED))
	type placed struct {
		video Video
		at    float64
	}
	order := make([]placed, len(src))
	for i, v := range src {
		order[i] = placed{v, float64(i) + rotationSpread*rnd.Float64()}
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i].at < order[j].at })
	out := make([]Video, len(src))
	for i, o := range order {
		out[i] = o.video
	}
	return out
}

// Rotate moves videos a little around their rank with the page's seed, so a new visit shows something else and the
// best ones still come first.
func Rotate(p Pool, seed int64) Pool {
	p.Subscriptions = rotate(p.Subscriptions, seed^0x5EED1234)
	p.Discovery = rotate(p.Discovery, seed^0xD15C0A7)
	return p
}

// NewSeed is a non-zero random rotation seed for a first page.
func NewSeed() int64 {
	for {
		if s := rand.Int64(); s != 0 {
			return s
		}
	}
}
