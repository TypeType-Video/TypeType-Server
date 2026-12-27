package api

import (
	"context"
	"net/http"
	"slices"
	"sync"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

// signals are what a home page starts from. The whole history tells the taste; only the videos of the page's own service
// can lead to others.
type signals struct {
	history   []recommend.Watched
	starts    []recommend.Watched
	favorites []string
	noMusic   bool
}

// leads reports whether a video of this service can lead to others.
func leads(url string, svc int) bool {
	return recommend.ServiceID(url) == svc && (svc != 0 || store.VideoID(url) != "")
}

const historySignals = 240

// serviceAddresses are the addresses the history of a service other than YouTube is found by.
var serviceAddresses = map[int][]string{5: {"%bilibili.com/%", "%b23.tv/%"}, 6: {"%nicovideo.jp/%", "%nico.ms/%"}}

func (p *recPools) profile(r *http.Request, user string, svc int) (*recommend.Profile, *signals, error) {
	ctx := r.Context()
	pr := &recommend.Profile{Seen: map[string]bool{}, Subscriptions: map[string]bool{}, Favorites: map[string]bool{}, WatchLater: map[string]bool{},
		Disliked: map[string]bool{}, ChannelTaste: map[string]int{}}
	sig := &signals{}
	rows, err := p.s.DB.Query(ctx, `SELECT 's', channel_url FROM subscriptions WHERE user_id = $1
UNION ALL (SELECT 'f', video_url FROM favorites WHERE user_id = $1 ORDER BY favorited_at DESC)
UNION ALL SELECT 'liked channel', channel_url FROM favorites WHERE user_id = $1 AND channel_url <> ''
UNION ALL SELECT 'd', video_url FROM disliked_videos WHERE user_id = $1
UNION ALL SELECT 'disliked channel', max(channel_url) FROM history WHERE user_id = $1 AND channel_url <> ''
AND url IN (SELECT video_url FROM disliked_videos WHERE user_id = $1) GROUP BY url
UNION ALL SELECT 'w', url FROM watch_later WHERE user_id = $1`, user)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var kind, v string
		if rows.Scan(&kind, &v) != nil {
			continue
		}
		switch kind {
		case "s":
			pr.Subscriptions[v] = true
		case "f":
			pr.Favorites[v] = true
			if leads(v, svc) {
				sig.favorites = append(sig.favorites, v)
			}
		case "liked channel":
			pr.ChannelTaste[v]++
		case "disliked channel":
			pr.ChannelTaste[v]--
		case "d":
			pr.Disliked[v] = true
		case "w":
			pr.WatchLater[v] = true
		}
	}
	rows.Close()
	if sig.history, err = p.watched(ctx, user, svc); err != nil {
		return nil, nil, err
	}
	for _, w := range sig.history {
		pr.Seen[recommend.SeenKey(w.URL)] = true
		if leads(w.URL, svc) {
			sig.starts = append(sig.starts, w)
		}
	}
	hidden, err := p.s.listFilter(r, user)
	if err != nil {
		return nil, nil, err
	}
	pr.Hidden, sig.noMusic = hidden, p.s.hidesMusic(r, user)
	return pr, sig, nil
}

// startsWithoutMusic leaves the music watched out of what leads to other videos: beside a song there are mostly songs.
func (p *recPools) startsWithoutMusic(ctx context.Context, starts []recommend.Watched) []recommend.Watched {
	videos := make([]youtube.VideoItem, len(starts))
	for i, w := range starts {
		videos[i] = youtube.VideoItem{URL: w.URL, Title: w.Title, UploaderURL: w.ChannelURL}
	}
	music, err := p.s.musicAmong(ctx, videos)
	if err != nil {
		p.s.Log.Warn("music watched", "err", err)
		return starts
	}
	return slices.DeleteFunc(slices.Clone(starts), func(w recommend.Watched) bool { return music[w.URL] })
}

// markMusic drops the music before the pool is cut to its size, so other videos take the room.
func (p *recPools) markMusic(ctx context.Context, pr *recommend.Profile, lists ...[]youtube.VideoItem) {
	music, err := p.s.musicAmong(ctx, slices.Concat(lists...))
	if err != nil {
		p.s.Log.Warn("music proposed", "err", err)
		return
	}
	for url := range music {
		pr.Seen[recommend.SeenKey(url)] = true
	}
}

// watched is the recent history of a service, newest first, with where each video was left.
func (p *recPools) watched(ctx context.Context, user string, svc int) ([]recommend.Watched, error) {
	among, args := "", []any{user, historySignals}
	if addresses := serviceAddresses[svc]; addresses != nil {
		among, args = " AND url LIKE ANY($3)", append(args, addresses)
	}
	rows, err := p.s.DB.Query(ctx, `SELECT h.url, h.title, h.channel_url, h.duration, GREATEST(h.progress, COALESCE(p.position, 0) / 1000)
FROM (SELECT url, title, channel_url, duration, progress, watched_at FROM history WHERE user_id = $1`+among+`
ORDER BY watched_at DESC, id DESC LIMIT $2) h LEFT JOIN progress p ON p.user_id = $1 AND p.video_url = h.url ORDER BY h.watched_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []recommend.Watched
	for rows.Next() {
		var w recommend.Watched
		if err := rows.Scan(&w.URL, &w.Title, &w.ChannelURL, &w.Duration, &w.Position); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// markWatched looks the videos about to be proposed up in everything watched or refused, not only the recent history.
func (p *recPools) markWatched(ctx context.Context, pr *recommend.Profile, user string, lists ...[]youtube.VideoItem) {
	never, err := p.s.neverAgain(ctx, user, slices.Concat(lists...))
	if err != nil {
		p.s.Log.Warn("watched videos", "err", err)
		return
	}
	for url := range never {
		pr.Seen[recommend.SeenKey(url)] = true
	}
}

const (
	watchedChannelsMax = 4
	watchedChannelEach = 10
)

// latestOf are the latest videos, or Shorts, of channels watched often without being followed.
func (p *recPools) latestOf(ctx context.Context, channels []string, svc int, shorts bool) []recommend.Neighbours {
	if svc != 0 {
		return nil
	}
	found := make([]recommend.Neighbours, len(channels))
	var wg sync.WaitGroup
	for i, c := range channels {
		wg.Go(func() {
			tab := c
			if shorts {
				tab = shortsTab(c)
			}
			found[i].Seed = recommend.Seed{URL: c, Weight: 1, Source: recommend.Theme}
			ch, fail := p.s.cachedChannel(ctx, tab, "", "")
			if fail != nil || ch == nil {
				return
			}
			for _, v := range ch.Videos[:min(watchedChannelEach, len(ch.Videos))] {
				if recommend.IsShort(v) == shorts {
					found[i].Videos = append(found[i].Videos, v)
				}
			}
		})
	}
	wg.Wait()
	return found
}
