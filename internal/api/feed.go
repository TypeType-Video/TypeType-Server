package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"typetype.dev/server/internal/config"
	"typetype.dev/server/internal/db"
	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/youtube"
)

// feedVideo is a video of the channel answer it came from, shared by every feed that lists it and read-only, with the
// subscriptions that brought it.
type feedVideo struct {
	*youtube.VideoItem
	sources []string
}

type feedSnapshot struct {
	generation  int64
	generatedAt int64
	builtAt     time.Time
	videos      []feedVideo
	retryAt     time.Time
	partial     bool
	kept        int
	notes       atomic.Pointer[notificationMemo]
}

// feeds builds each user's subscription feed from the first page of every subscribed channel (and its live tab),
// keeps the last two generations so open cursors stay valid, and rebuilds in the background for users seen in the
// last active window once the feed is older than the freshness setting.
type feeds struct {
	s         *Server
	mu        sync.Mutex
	current   map[string]*feedSnapshot
	previous  map[string]*feedSnapshot
	building  map[string]chan struct{}
	again     map[string]bool
	touched   map[string]time.Time
	stay      map[string]time.Time
	preparing map[string]feedPreparation
	channels  sync.Map
	storing   sync.Mutex
	channel   func(ctx context.Context, raw, page string) (*youtube.Channel, error)
	gen       int64
	queue     *feedQueue
	freshness time.Duration
	activeWin time.Duration
}

func newFeeds(s *Server) *feeds {
	f := &feeds{s: s, channel: s.YT.Channel, current: map[string]*feedSnapshot{}, previous: map[string]*feedSnapshot{}, building: map[string]chan struct{}{}, again: map[string]bool{},
		touched: map[string]time.Time{}, stay: map[string]time.Time{}, preparing: map[string]feedPreparation{},
		freshness: time.Duration(max(300, min(config.IntEnv("SUBSCRIPTION_FEED_FRESHNESS_SECONDS", 720), 86400))) * time.Second,
		activeWin: time.Duration(max(300, min(config.IntEnv("SUBSCRIPTION_FEED_ACTIVE_WINDOW_SECONDS", 3600), 7*86400))) * time.Second}
	f.queue = newFeedQueue(max(1, min(config.IntEnv("SUBSCRIPTION_FEED_MAX_CONCURRENT_FETCHES", 20), 20)), youtubeFeedPace, f.askChannel)
	go f.queue.runLater(f.askOlder)
	go f.loop()
	return f
}

func feedKey(v youtube.VideoItem) string {
	if v.URL != "" {
		return v.URL
	}
	if v.ID != "" {
		return v.ID
	}
	return v.UploaderURL + "|" + v.Title
}

func (f *feeds) loop() {
	for range time.Tick(time.Minute) {
		f.mu.Lock()
		var due, left []string
		for u, at := range f.touched {
			if time.Since(at) > f.activeWin {
				delete(f.touched, u)
				delete(f.preparing, u)
				f.queue.drop(u)
				left = append(left, u)
				continue
			}
			if c := f.current[u]; c == nil || f.due(c, time.Now()) {
				due = append(due, u)
			}
		}
		f.mu.Unlock()
		for _, u := range due {
			f.refresh(u)
		}
		for _, u := range left {
			f.leave(u, f.visitDays(u), time.Now())
		}
		f.forget(time.Now(), feedAwayVideos)
		f.forgetChannels(time.Now())
	}
}

// refresh starts a rebuild; asked again while one runs (a subscription added mid-build), it runs one more after.
func (f *feeds) refresh(user string) chan struct{} {
	f.mu.Lock()
	if ch, ok := f.building[user]; ok {
		f.again[user] = true
		f.mu.Unlock()
		return ch
	}
	ch := make(chan struct{})
	f.building[user] = ch
	prev := f.current[user]
	f.mu.Unlock()
	go func() {
		defer func() {
			f.mu.Lock()
			delete(f.building, user)
			rerun := f.again[user]
			delete(f.again, user)
			f.mu.Unlock()
			close(ch)
			if rerun {
				f.refresh(user)
			}
		}()
		snap := f.build(context.Background(), user, prev)
		if snap == nil {
			return
		}
		f.mu.Lock()
		f.publish(user, prev, snap)
		f.mu.Unlock()
	}()
	return ch
}

func (f *feeds) invalidate(user string) {
	f.mu.Lock()
	if c := f.current[user]; c != nil {
		c.generatedAt = 0
	}
	f.mu.Unlock()
	f.refresh(user)
}

func (f *feeds) build(ctx context.Context, user string, prev *feedSnapshot) *feedSnapshot {
	rows, err := f.s.DB.Query(ctx, "SELECT channel_url FROM subscriptions WHERE user_id = $1", user)
	if err != nil {
		return nil
	}
	var urls []string
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			urls = append(urls, u)
		}
	}
	rows.Close()
	carried := map[string][]*youtube.VideoItem{}
	if prev != nil {
		for _, e := range prev.videos {
			for _, src := range e.sources {
				carried[src] = append(carried[src], e.VideoItem)
			}
		}
	}
	type outcome struct {
		url     string
		videos  []*youtube.VideoItem
		retryAt time.Time
	}
	var tabs []string
	for _, u := range urls {
		if strings.Contains(u, "youtube.com") {
			tabs = append(tabs, u, liveTab(u))
		}
	}
	asOf := f.freshen(ctx, user, tabs, prev)
	kept := f.deepen(ctx, tabs)
	asked := time.Now()
	partial := slices.ContainsFunc(tabs, func(t string) bool { return f.known(t).at.IsZero() })
	out := make([]outcome, 0, len(urls))
	for _, u := range urls {
		if !strings.Contains(u, "youtube.com") {
			out = append(out, outcome{u, carried[u], time.Time{}})
			continue
		}
		main, live := f.known(u), f.known(liveTab(u))
		var vids []*youtube.VideoItem
		for i := range main.videos {
			if v := &main.videos[i]; !v.IsLive {
				vids = append(vids, v)
			}
		}
		for i := range live.videos {
			vids = append(vids, &live.videos[i])
		}
		if !main.ok || len(main.videos) == 0 || !live.ok {
			seen := map[string]bool{}
			for _, v := range vids {
				seen[feedKey(*v)] = true
			}
			for _, v := range carried[u] {
				if !seen[feedKey(*v)] && (v.IsLiveContent && !live.ok || !v.IsLiveContent && (!main.ok || len(main.videos) == 0)) {
					vids = append(vids, v)
				}
			}
		}
		out = append(out, outcome{u, vids, earliest(f.nextAsk(main, asked), f.nextAsk(live, asked))})
	}
	videos := []feedVideo{}
	place := map[string]int{}
	var retryAt time.Time
	for _, o := range out {
		retryAt = earliest(retryAt, o.retryAt)
		from := []string{o.url}
		for _, v := range o.videos {
			k := feedKey(*v)
			i, ok := place[k]
			if !ok {
				place[k] = len(videos)
				videos = append(videos, feedVideo{v, from})
				continue
			}
			e := &videos[i]
			if v.IsLiveContent && !e.IsLiveContent {
				e.VideoItem = v
			}
			if !contains(e.sources, o.url) {
				e.sources = append(slices.Clip(e.sources), o.url)
			}
		}
	}
	now := time.Now().UnixMilli()
	stamp := func(v feedVideo) int64 {
		if v.IsLive {
			return now
		}
		return videoStamp(*v.VideoItem)
	}
	sort.SliceStable(videos, func(i, j int) bool {
		a, b := stamp(videos[i]), stamp(videos[j])
		if a != b {
			return a > b
		}
		return feedKey(*videos[i].VideoItem) < feedKey(*videos[j].VideoItem)
	})
	if !asOf.IsZero() {
		now = asOf.UnixMilli()
	}
	return &feedSnapshot{generatedAt: now, builtAt: time.Now(), videos: slices.Clone(videos), retryAt: retryAt, partial: partial, kept: kept}
}

func liveTab(channel string) string { return strings.TrimRight(channel, "/") + "/streams" }

// videoStamp is when a video came out, or a time before any other when YouTube does not say.
func videoStamp(v youtube.VideoItem) int64 {
	if v.Uploaded >= 0 {
		return v.Uploaded
	}
	if v.PublishedAt != nil && *v.PublishedAt >= 0 {
		return *v.PublishedAt
	}
	return -1 << 50
}

type feedCursor struct {
	Generation   int64  `json:"g"`
	Offset       int    `json:"o"`
	Limit        int    `json:"l"`
	HideLive     bool   `json:"h"`
	HideUpcoming bool   `json:"u"`
	HideMember   bool   `json:"m"`
	Selection    string `json:"s"`
	Oldest       bool   `json:"r"`
}

func (s *Server) feedRoutes(rt *Router) {
	rt.Handle("GET", "/subscriptions/feed", s.authed(s.subscriptionFeed))
}

func (s *Server) subscriptionFeed(w http.ResponseWriter, r *http.Request, user string) {
	q := r.URL.Query()
	group := q.Get("groupId")
	if q.Has("groupId") && strings.TrimSpace(group) == "" || q.Has("ungrouped") && q.Get("ungrouped") != "true" && q.Get("ungrouped") != "false" ||
		group != "" && q.Get("ungrouped") == "true" {
		plain(w, r, http.StatusBadRequest, "Invalid subscription filter")
		return
	}
	ungrouped := q.Get("ungrouped") == "true"
	cursorRaw := q.Get("cursor")
	if cursorRaw == "" && group != "" {
		var ok bool
		s.DB.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM subscription_groups WHERE user_id = $1 AND id = $2)", user, group).Scan(&ok)
		if !ok {
			httpx.Error(w, r, http.StatusNotFound, "Subscription group not found", "subscription_group_not_found")
			return
		}
	}
	page, limit := 0, 30
	if n, err := strconv.Atoi(q.Get("page")); err == nil {
		page = max(0, min(n, 10000))
	}
	if n, err := strconv.Atoi(q.Get("limit")); err == nil {
		limit = max(1, min(n, 100))
	}
	oldest := false
	switch q.Get("order") {
	case "", "newest":
	case "oldest":
		oldest = true
	default:
		plain(w, r, http.StatusBadRequest, "Invalid feed order")
		return
	}
	st, err := s.settings(r, user)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	selKey := "all"
	if group != "" {
		selKey = "group:" + group
	} else if ungrouped {
		selKey = "ungrouped"
	}
	w.Header().Set("Cache-Control", "no-store")
	f := s.feeds
	if cursorRaw == "" {
		f.catchUp(r.Context(), user)
	}
	f.mu.Lock()
	f.touched[user] = time.Now()
	cur, prev := f.current[user], f.previous[user]
	_, building := f.building[user]
	if cur != nil && (len(cur.videos) > 0 || cur.retryAt.IsZero()) {
		delete(f.preparing, user)
	}
	f.mu.Unlock()
	if cur == nil {
		f.refresh(user)
		f.writePreparing(w, user, time.Second)
		return
	}
	if !building && f.due(cur, time.Now()) {
		f.refresh(user)
		building = true
	}
	// Nothing read yet is not an empty feed: YouTube refused, and the channels are still in line.
	if len(cur.videos) == 0 && !cur.retryAt.IsZero() {
		f.writePreparing(w, user, 5*time.Second)
		return
	}
	snap, start, skip := cur, 0, page*limit
	if cursorRaw != "" {
		var c feedCursor
		b, err := base64.RawURLEncoding.DecodeString(cursorRaw)
		if err != nil || json.Unmarshal(b, &c) != nil || c.Limit != limit || c.HideLive != st.HideSubscriptionLiveStreams || c.HideUpcoming != st.HideSubscriptionUpcomingStreams ||
			c.HideMember != st.HideMembersOnlyContent || c.Selection != selKey || c.Oldest != oldest {
			httpx.Error(w, r, http.StatusBadRequest, "Invalid subscription feed cursor", "subscription_feed_invalid_cursor")
			return
		}
		switch {
		case c.Generation == cur.generation:
		case prev != nil && c.Generation == prev.generation:
			snap = prev
		default:
			httpx.Error(w, r, http.StatusConflict, "Subscription feed generation is no longer available", "subscription_feed_stale_generation")
			return
		}
		start, skip = c.Offset, 0
	}
	allowed, err := s.selectionChannels(r, user, group, ungrouped)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var hidden map[string]bool
	if allowed == nil {
		if hidden, err = s.hiddenFromAll(r, user); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	blocked, err := s.listFilter(r, user)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dismissed, err := s.hiddenVideos(r.Context(), user, hiddenFromSubscriptions)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	focus := s.focusFor(r.Context(), user)
	canon := map[string]string{}
	videos, following := feedPage(snap.videos, start, skip, limit, oldest, func(v feedVideo) bool {
		if hiddenFromFeed(st, v.VideoItem) {
			return false
		}
		if allowed != nil && !anyIn(v.sources, allowed, canon) {
			return false
		}
		if len(hidden) > 0 && allIn(v.sources, hidden, canon) {
			return false
		}
		if len(dismissed) > 0 && dismissed[videoKey(v.URL)] > 0 {
			return false
		}
		return !blocked(*v.VideoItem) && (focus == nil || focus.keepsFeedVideo(*v.VideoItem))
	})
	var next *string
	if following >= 0 {
		b, _ := json.Marshal(feedCursor{snap.generation, following, limit, st.HideSubscriptionLiveStreams, st.HideSubscriptionUpcomingStreams, st.HideMembersOnlyContent, selKey, oldest})
		n := base64.RawURLEncoding.EncodeToString(b)
		next = &n
	}
	gen, at := snap.generation, snap.generatedAt
	httpx.JSON(w, http.StatusOK, map[string]any{"videos": videos, "nextpage": next, "generation": gen, "generatedAt": at, "refreshing": building || snap.partial})
}

// feedPage walks the feed in the asked order from start, passes over skip kept videos, and stops one kept video past
// the page: its place is where the next page starts, or -1 when there is none. The filters run on the first page's
// worth of videos instead of the whole feed, and only the page is copied out. A place in the feed, unlike a count of
// kept videos, does not move when the user hides or blocks one between two pages.
func feedPage(all []feedVideo, start, skip, limit int, oldest bool, keep func(feedVideo) bool) ([]youtube.VideoItem, int) {
	videos := []youtube.VideoItem{}
	kept := 0
	for k := max(0, start); k < len(all); k++ {
		i := k
		if oldest {
			i = len(all) - 1 - k
		}
		if !keep(all[i]) {
			continue
		}
		if kept >= skip+limit {
			return videos, k
		}
		if kept >= skip {
			videos = append(videos, *all[i].VideoItem)
		}
		kept++
	}
	return videos, -1
}

// anyIn reports whether one of the source URLs is allowed. canon remembers each source's canonical form for the
// request: a feed holds hundreds of videos but only as many sources as subscriptions, and parsing each URL again
// took half of a notifications request.
func anyIn(urls []string, allowed map[string]bool, canon map[string]string) bool {
	for _, u := range urls {
		c, ok := canon[u]
		if !ok {
			c = db.CanonicalChannelURL(u)
			canon[u] = c
		}
		if allowed[c] {
			return true
		}
	}
	return false
}

// allIn reports whether every source URL is in the set: a video a hidden channel shares with a shown one stays.
func allIn(urls []string, set map[string]bool, canon map[string]string) bool {
	for _, u := range urls {
		c, ok := canon[u]
		if !ok {
			c = db.CanonicalChannelURL(u)
			canon[u] = c
		}
		if !set[c] {
			return false
		}
	}
	return len(urls) > 0
}

// hiddenFromAll is the set of channels in a group its owner keeps out of the All feed; they still show in the group.
func (s *Server) hiddenFromAll(r *http.Request, user string) (map[string]bool, error) {
	rows, err := s.DB.Query(r.Context(), `SELECT m.channel_url FROM subscription_group_memberships m
JOIN subscription_groups g ON g.id = m.group_id WHERE m.user_id = $1 AND g.user_id = $1 AND g.hidden_from_all`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			out[db.CanonicalChannelURL(u)] = true
		}
	}
	return out, rows.Err()
}

// selectionChannels is the set of channels a group (or the ungrouped selection) covers; nil means every channel.
func (s *Server) selectionChannels(r *http.Request, user, group string, ungrouped bool) (map[string]bool, error) {
	if group == "" && !ungrouped {
		return nil, nil
	}
	items, err := s.subscriptions(r, user, group, ungrouped, false)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, it := range items {
		out[db.CanonicalChannelURL(it.ChannelURL)] = true
	}
	return out, nil
}
