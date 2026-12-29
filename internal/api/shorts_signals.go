package api

import (
	"context"
	"math/rand/v2"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

const (
	// shortsOffered is how many candidates the recommender chooses among, wantedOffered how many of them may come from
	// what it asked for: the rest lets it look elsewhere.
	shortsOffered = 300
	wantedOffered = 180
	// knownEnough is how many viewings say enough by themselves, without what was learnt before them.
	knownEnough = 20
	wantedKept  = 24 * time.Hour
	wantedMost  = 8
	// wantedChannels are drawn anew at each page: only some of them are asked for, the others are there already.
	wantedChannels = 24
	// channelsBefore is how many channels liked before the last viewings the recommender may ask for again.
	channelsBefore = 60
	shortsHistory  = recommender.CatShortsHistory
)

// shortsGuide has the recommender choose the Shorts of one person, within what they let it know. Nil leaves the choice
// to the server.
type shortsGuide struct {
	s        *Server
	user     string
	settings recommender.Settings
}

func (s *Server) shortsGuide(ctx context.Context, user string) *shortsGuide {
	if !s.rec.offered(ctx, s.recommenderAdmin) {
		return nil
	}
	st, err := s.rec.settings.Get(ctx, user)
	if err != nil || !guidesShorts(st) {
		return nil
	}
	return &shortsGuide{s, user, st}
}

func guidesShorts(st recommender.Settings) bool {
	return st.Enabled && !slices.Contains(st.UnusedData, shortsHistory)
}

type wantedShorts struct {
	Subjects []string `json:"s"`
	Channels []string `json:"c"`
}

func wantedKey(user string) string { return "shorts:wanted:" + user }

// wanted is what the recommender asked for last time, for this page.
func (g *shortsGuide) wanted(ctx context.Context) []string {
	var w wantedShorts
	raw, ok, err := g.s.Cache.Get(ctx, wantedKey(g.user))
	if err != nil || !ok || !unpack(raw, &w) {
		return nil
	}
	return slices.Concat(w.Subjects, w.Channels)
}

func (g *shortsGuide) want(ctx context.Context, answer recommender.ShortsAnswer) {
	w := wantedShorts{}
	for _, name := range answer.Subjects {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" && len(name) <= 40 && !isChannel(name) && len(w.Subjects) < wantedMost {
			w.Subjects = append(w.Subjects, name)
		}
	}
	for _, c := range answer.Channels {
		if strings.HasPrefix(c, "https://www.youtube.com/") && len(w.Channels) < wantedChannels {
			w.Channels = append(w.Channels, c)
		}
	}
	if raw, err := pack(w); err == nil {
		g.s.Cache.Set(ctx, wantedKey(g.user), raw, wantedKept)
	}
}

// choose asks the recommender for the next Shorts among these. False leaves the page to the server.
func (g *shortsGuide) choose(r *http.Request, cands []recommend.ShortCandidate, wanted []string, taste *recommend.ShortsTaste,
	profile *recommend.Profile, starts []recommend.Watched, visit recommend.ShortsVisit, limit int, now time.Time) ([]recommend.ShortCandidate, bool) {
	if g.s.rec.shorts.Resting(now) {
		return nil, false
	}
	cands = append(slices.Clip(cands), g.s.shelves.atHand(cands)...)
	watches := g.watches(r.Context(), taste.Last, now)
	offered := offeredShorts(recommend.EligibleShorts(cands, taste, profile, visit.Served), wanted, len(watches) >= knownEnough, visit.Rand)
	req := recommender.ShortsRequest{Now: now.UnixMilli(), Seed: visit.Rand.Int64N(1 << 53), Limit: limit, Interests: g.interests(taste, now),
		Hidden: g.hidden(r.Context()), Watches: watches, Finished: g.finished(starts, len(taste.Last)),
		Recent: []recommender.Short{}, Candidates: []recommender.Short{}, Memory: g.memory(taste)}
	if g.toldAll() {
		req.Channels = taste.ChannelsLikedBefore(channelsBefore, now.UnixMilli())
	}
	by := make(map[string]recommend.ShortCandidate, len(offered))
	for _, c := range offered {
		by[c.Video.URL] = c
		req.Candidates = append(req.Candidates, offeredShort(c, profile))
	}
	for _, c := range visit.Recent {
		req.Recent = append(req.Recent, offeredShort(c, profile))
	}
	answer, ok := g.s.rec.shorts.Next(r.Context(), req)
	if !ok {
		return nil, false
	}
	g.s.pictures.bring(answer.Pictures, by)
	var picked []recommend.ShortCandidate
	for _, v := range answer.Videos {
		if c, known := by[v.URL]; known && len(picked) < limit {
			picked = append(picked, c)
			delete(by, v.URL)
		}
	}
	g.want(r.Context(), answer)
	g.remember(r.Context(), taste, answer.Memory)
	return picked, len(picked) > 0
}

// toldAll is false for someone who left viewings out: a taste does not say which viewing it comes from.
func (g *shortsGuide) toldAll() bool {
	return len(g.settings.ExcludedItems)+len(g.settings.IgnoredSignals)+len(g.settings.RetentionDays) == 0
}

// interests are what the person named, and what the server learnt they like before the viewings it still has.
func (g *shortsGuide) interests(taste *recommend.ShortsTaste, now time.Time) []string {
	named := g.settings.CustomInterests
	if n := len(taste.Last); n >= knownEnough || n >= taste.Turn || !g.toldAll() {
		return named
	}
	// An empty list, never null: the recommender would turn the request away.
	return append(slices.Clip(slices.Clone(named)), taste.LikedBefore(likedSubjects, now.UnixMilli())...)
}

func offeredShort(c recommend.ShortCandidate, p *recommend.Profile) recommender.Short {
	v := c.Video
	return recommender.Short{URL: v.URL, Key: c.Key, Title: v.Title, ChannelURL: v.UploaderURL, Subject: c.Subject, Gain: c.Gain, Views: v.ViewCount,
		Uploaded: v.Uploaded, Followed: p.Subscriptions[v.UploaderURL]}
}

// offeredShare is how many Shorts a source may offer for one of each subject: some hold many subjects at once.
var offeredShare = map[recommend.Source]int{recommend.Exploration: 60, recommend.Neighbour: 60, recommend.Theme: 6, recommend.Subscription: 3}

// offeredShorts draws what the recommender looks at, some of every subject: another choice at each page, so two visits
// differ. The subjects anyone gets only fill what is left once someone is known: what they bring is liked half as often as
// what comes from their own interests, and less than what YouTube plays to anyone.
func offeredShorts(cands []recommend.ShortCandidate, wanted []string, known bool, luck *rand.Rand) []recommend.ShortCandidate {
	luck.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
	asked := map[string]bool{}
	for _, name := range wanted {
		asked[name] = true
	}
	var out, rest []recommend.ShortCandidate
	for _, c := range cands {
		if len(out) < wantedOffered && (asked[c.Subject] || asked[c.Video.UploaderURL]) {
			// Its place on the shelf says nothing to someone who asked for it, unless the subject is as wide as #comedy,
			// where most Shorts only want to be seen.
			if c.Subject != "" && !slices.Contains(shortsSubjects, c.Subject) {
				c.Gain = foundGain
			}
			out = append(out, c)
		} else {
			rest = append(rest, c)
		}
	}
	type turn struct {
		short recommend.ShortCandidate
		at    int
	}
	taken, turns := map[string]int{}, make([]turn, len(rest))
	for i, c := range rest {
		group, share := c.Subject, 1
		if group == "" {
			group, share = "source "+strconv.Itoa(int(c.Source)), offeredShare[c.Source]
		}
		turns[i] = turn{c, taken[group] / max(share, 1)}
		if known && c.Subject != "" {
			turns[i].at += shortsOffered
		}
		taken[group]++
	}
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].at < turns[j].at })
	for _, t := range turns[:min(len(turns), shortsOffered-len(out))] {
		out = append(out, t.short)
	}
	return out
}

// watches are the viewings the person lets the recommender know.
func (g *shortsGuide) watches(ctx context.Context, last []recommend.KeptWatch, now time.Time) []recommender.ShortWatch {
	filter := recommender.NewDataFilter(g.settings, now.UnixMilli(), map[string]bool{"history": true})
	excluded, ignored := map[uint32]bool{}, map[string]bool{}
	for _, u := range g.refs(ctx, g.settings.ExcludedItems, "url") {
		excluded[recommend.ShortKey(u)] = true
	}
	for _, ref := range g.settings.IgnoredSignals {
		if id, ok := strings.CutPrefix(ref, "channel:"); ok {
			ignored[id] = true
		}
	}
	out := make([]recommender.ShortWatch, 0, len(last))
	for _, w := range last {
		if excluded[w.Key] || ignored[w.Channel[strings.LastIndex(w.Channel, "/")+1:]] || !filter.Recent(shortsHistory, w.At) {
			continue
		}
		out = append(out, recommender.ShortWatch{Title: w.Title, ChannelURL: w.Channel, Subject: w.Subject, Duration: w.Duration,
			Watched: w.Watched, Refused: w.Refused, At: w.At, Key: w.Key})
	}
	return out
}

// finished gives a first idea of someone whose Shorts say little yet.
func (g *shortsGuide) finished(starts []recommend.Watched, known int) []recommender.FinishedVideo {
	out := []recommender.FinishedVideo{}
	if known >= knownEnough || slices.Contains(g.settings.UnusedData, recommender.CatHistory) {
		return out
	}
	for _, h := range finishedVideos(starts) {
		out = append(out, recommender.FinishedVideo{Title: h.Title, ChannelURL: h.ChannelURL})
	}
	return out
}

// hidden are the titles of the subjects the person hid, each named by one of its videos.
func (g *shortsGuide) hidden(ctx context.Context) []string {
	return g.refs(ctx, g.settings.MutedGroups, "title")
}

// refs reads a column of the history rows these references name, by their own id or by their video.
func (g *shortsGuide) refs(ctx context.Context, refs []string, column string) []string {
	ids, out := []string{}, []string{}
	for _, ref := range refs {
		kind, id, _ := strings.Cut(ref, ":")
		if kind == "video" && column == "url" {
			out = append(out, id)
		} else if id != "" && kind != "favorite" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out
	}
	rows, err := g.s.DB.Query(ctx, "SELECT DISTINCT "+column+" FROM history WHERE user_id = $1 AND (id = ANY($2) OR url = ANY($3)) LIMIT 100",
		g.user, ids, watchAddresses(ids))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil && v != "" {
			out = append(out, v)
		}
	}
	return out
}

func watchAddresses(ids []string) []string {
	out := []string{}
	for _, id := range ids {
		if u := "https://www.youtube.com/watch?v=" + id; store.VideoID(u) == id {
			out = append(out, u)
		}
	}
	return out
}

func shortVideos(cands []recommend.ShortCandidate) []youtube.VideoItem {
	out := make([]youtube.VideoItem, len(cands))
	for i, c := range cands {
		out[i] = c.Video
	}
	return out
}
