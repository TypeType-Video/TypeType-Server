package api

import (
	"errors"
	"math/rand/v2"
	"net/http"
	"slices"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

// shortPlayed is one Short as an app reports it once left. Watched counts the loops, in seconds.
type shortPlayed struct {
	URL        string  `json:"url"`
	Title      string  `json:"title"`
	ChannelURL string  `json:"channelUrl"`
	Duration   float64 `json:"duration"`
	Watched    float64 `json:"watched"`
	Refused    bool    `json:"notInterested"`
}

// shortsRequest asks for what comes next. Played is what the server does not know yet; Earlier, the rest of the visit,
// is only sent when nothing is kept, and Pending are the Shorts the app still has ahead.
type shortsRequest struct {
	Service int           `json:"service"`
	Limit   int           `json:"limit"`
	Played  []shortPlayed `json:"played"`
	Earlier []shortPlayed `json:"earlier"`
	Pending []string      `json:"pending"`
	given   []string
}

const (
	shortsPage      = 10
	shortsPageMost  = 30
	playedMost      = 100
	earlierMost     = 300
	pendingMost     = 60
	likedSubjects   = 8
	likedChannels   = 4
	longestShort    = 200
	mostLoops       = 20
	longestTitle    = 300
	startingHistory = 60
	startingShare   = 0.8
)

func (s *Server) shortsNextRoutes(rt *Router) {
	rt.Handle("POST", "/recommendations/shorts/next", func(w http.ResponseWriter, r *http.Request) {
		user, ok := s.publicAccess(w, r)
		if !ok {
			return
		}
		var req shortsRequest
		if !decodeOr(w, r, &req, "Invalid body") {
			return
		}
		s.nextShorts(w, r, user, req)
	})
	rt.Handle("DELETE", "/recommendations/shorts/taste", s.authed(s.forgetShorts))
}

func (s *Server) nextShorts(w http.ResponseWriter, r *http.Request, user string, req shortsRequest) {
	page, err := s.pickNext(r, user, req)
	if err != nil {
		s.failShorts(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"items": page.items, "hasMore": page.more, "kept": page.kept, "preparing": page.preparing})
}

// errNoShorts tells a server YouTube refuses before it found any Short from someone who saw them all.
var errNoShorts = errors.New("YouTube gives no Shorts and none are kept")

func (s *Server) failShorts(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNoShorts) {
		httpx.Error(w, r, http.StatusServiceUnavailable, "No Shorts can be reached right now", "shorts_unavailable")
		return
	}
	s.fail(w, r, err)
}

type shortsPicked struct {
	items []youtube.VideoItem
	// more is false once nothing is left to show, preparing when some may come soon, kept whether what was played is
	// remembered.
	more, preparing, kept bool
}

func (s *Server) pickNext(r *http.Request, user string, req shortsRequest) (shortsPicked, error) {
	ctx, now := r.Context(), time.Now()
	out := shortsPicked{items: []youtube.VideoItem{}}
	if req.Service != 0 {
		return out, nil
	}
	known := user != "" && !isGuest(user)
	if known {
		off, err := s.shortsUnlearned(ctx, user)
		if err != nil {
			return out, err
		}
		out.kept = !off
	}
	profile, starts, start := &recommend.Profile{}, []recommend.Watched(nil), func(*recommend.ShortsTaste) {}
	var guide *shortsGuide
	if known {
		pr, sig, err := s.recs.profile(r, user, 0)
		if err != nil {
			return out, err
		}
		profile, starts = pr, sig.starts
		if out.kept {
			start = func(t *recommend.ShortsTaste) { startFrom(t, starts, now) }
			guide = s.shortsGuide(ctx, user)
		}
	}
	about := s.shelves.about(slices.Concat(playedURLs(req.Played), playedURLs(req.Earlier), req.Pending, last(req.given, pendingMost)))
	played := watchedShorts(req.Played[:min(len(req.Played), playedMost)], about, now)
	taste, err := recommend.NewShortsTaste(), error(nil)
	switch {
	case out.kept && len(played) > 0:
		if taste, err = s.learnShorts(ctx, user, played, start, guide != nil, now.UnixMilli()); err != nil {
			return out, err
		}
	case out.kept:
		if taste, _ = s.shortsTaste(ctx, user); taste.Turn == 0 {
			start(taste)
		}
	default:
		for _, p := range append(watchedShorts(last(req.Earlier, earlierMost), about, now), played...) {
			taste.Learn(p)
		}
	}
	limit := req.Limit
	if limit <= 0 {
		limit = shortsPage
	}
	visit := recommend.ShortsVisit{First: len(req.Played)+len(req.Earlier)+len(req.Pending)+len(req.given) == 0,
		Rand: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))}
	before := append(playedURLs(last(req.Played, 12)), last(req.Pending, pendingMost)...)
	for _, u := range append(before, req.given...) {
		visit.Served = append(visit.Served, recommend.ShortKey(u))
	}
	var wanted []string
	if guide != nil {
		wanted = guide.wanted(ctx)
	}
	if len(wanted) == 0 {
		wanted = append(taste.LikedSubjects(likedSubjects, now.UnixMilli()), taste.LikedChannels(likedChannels, now.UnixMilli())...)
	}
	cands, err := s.shortsCandidates(r, user, known, wanted, taste.Seen, visit.Served)
	if err != nil {
		return out, err
	}
	visit.Recent = recentShorts(visit.Served, about, cands)
	limit = min(limit, shortsPageMost)
	var picked []recommend.ShortCandidate
	if guide != nil {
		picked, _ = guide.choose(r, cands, wanted, taste, profile, starts, visit, limit, now)
		if out.items, err = s.homeItems(r, user, shortVideos(picked), false); err != nil {
			return out, err
		}
		for _, c := range picked {
			visit.Served, visit.Recent = append(visit.Served, c.Key), append(visit.Recent, c)
		}
	}
	if missing := limit - len(out.items); missing > 0 {
		own := recommend.PickShorts(cands, taste, profile, visit, missing, now)
		items, err := s.homeItems(r, user, shortVideos(own), false)
		if err != nil {
			return out, err
		}
		picked, out.items = append(picked, own...), append(out.items, items...)
	}
	out.more = len(picked) > 0
	if len(picked) < limit {
		s.shelves.found(ctx, foundSoon)
		out.preparing = s.shelves.busy() || s.shelves.mayFind(now)
	}
	if len(cands) == 0 && !out.preparing && s.shelves.bare() {
		return out, errNoShorts
	}
	return out, nil
}

// recentShorts says what the last Shorts given were, on a shelf or in the person's own pool, which no shelf holds.
func recentShorts(served []uint32, about map[uint32]recommend.ShortCandidate, cands []recommend.ShortCandidate) []recommend.ShortCandidate {
	missing := map[uint32]bool{}
	for _, k := range served {
		if _, ok := about[k]; !ok {
			missing[k] = true
		}
	}
	for _, c := range cands {
		if missing[c.Key] {
			about[c.Key] = c
		}
	}
	var out []recommend.ShortCandidate
	for _, k := range served {
		if c, ok := about[k]; ok {
			out = append(out, c)
		}
	}
	return out
}

func last[T any](list []T, n int) []T { return list[max(0, len(list)-n):] }

func playedURLs(played []shortPlayed) []string {
	out := make([]string, len(played))
	for i, p := range played {
		out[i] = p.URL
	}
	return out
}

// watchedShorts trusts the shelves for what a Short is, and the app for what became of it, within what is possible.
func watchedShorts(played []shortPlayed, about map[uint32]recommend.ShortCandidate, now time.Time) []recommend.ShortWatch {
	out := make([]recommend.ShortWatch, 0, len(played))
	for _, p := range played {
		id := store.VideoID(p.URL)
		if id == "" {
			continue
		}
		w := recommend.ShortWatch{URL: p.URL, Title: string([]rune(p.Title)[:min(longestTitle, len([]rune(p.Title)))]), ChannelURL: p.ChannelURL,
			Duration: min(max(p.Duration, 0), longestShort), Refused: p.Refused, At: now.UnixMilli()}
		w.Watched = min(max(p.Watched, 0), w.Duration*mostLoops)
		if w.Duration == 0 {
			// Its length is not known: it teaches nothing, but it was seen.
			w.Watched = min(max(p.Watched, 0), longestShort)
		}
		if c, ok := about[recommend.ShortKey(p.URL)]; ok {
			w.Title, w.Subject = c.Video.Title, c.Subject
			if c.Video.UploaderURL != "" {
				w.ChannelURL = c.Video.UploaderURL
			}
		}
		out = append(out, w)
	}
	return out
}

// shortsCandidates are the Shorts of the person's own pool, then those of the subjects anyone may be shown.
func (s *Server) shortsCandidates(r *http.Request, user string, known bool, wanted []string, before, served []uint32) ([]recommend.ShortCandidate, error) {
	var out []recommend.ShortCandidate
	if known {
		pool, err := s.recs.resolve(r, user, 0, recommend.IntentAuto, true, firstPoolWait)
		if err != nil {
			return nil, err
		}
		own := func(list []youtube.VideoItem, src recommend.Source) {
			for i, v := range list {
				out = append(out, recommend.NewShortCandidate(v, src, "", subjectGain(i)))
			}
		}
		own(pool.Discovery, recommend.Theme)
		own(pool.Subscriptions, recommend.Subscription)
	}
	seen := make(map[uint32]bool, len(before)+len(served))
	for _, k := range slices.Concat(before, served) {
		seen[k] = true
	}
	shelved := s.shelves.gather(r.Context(), wanted, seen)
	if !known {
		return append(out, shelved...), nil
	}
	never, err := s.neverAgain(r.Context(), user, shortVideos(shelved))
	if err != nil {
		return nil, err
	}
	shelved = slices.DeleteFunc(shelved, func(c recommend.ShortCandidate) bool {
		_, gone := never[c.Video.URL]
		return gone
	})
	return append(out, shelved...), nil
}

// startFrom gives a first idea of someone who never opened the Shorts from the videos they finished.
func startFrom(taste *recommend.ShortsTaste, history []recommend.Watched, now time.Time) {
	for _, h := range finishedVideos(history) {
		taste.Hint(h.Title, h.ChannelURL, now.UnixMilli())
	}
}

func finishedVideos(history []recommend.Watched) []recommend.Watched {
	var out []recommend.Watched
	for _, h := range history[:min(len(history), startingHistory)] {
		if h.Duration > 0 && float64(h.Position) >= startingShare*float64(h.Duration) {
			out = append(out, h)
		}
	}
	return out
}
