package api

import (
	"cmp"
	"context"
	"time"

	"typetype.dev/server/internal/store"
)

var historyPageWaits = []time.Duration{3 * time.Second, 10 * time.Second}

const (
	historyRepairBatch = 4
	historyRepairWait  = 6 * time.Second
)

// openedStream is the page of a video this server read lately, without asking its provider again.
func (s *Server) openedStream(ctx context.Context, url string) *streamResponse {
	key := "stream:v7:" + url
	if v, ok := publicLocal.get(key); ok {
		if r, ok := v.(*streamResponse); ok {
			return r
		}
	}
	if s.Cache == nil {
		return nil
	}
	r, ok := readCached[*streamResponse](s, ctx, key)
	if !ok {
		return nil
	}
	return r
}

// completeHistory fills in what a client left blank in a viewing it just saved: it opened the video a moment ago, so
// the server still holds its page.
func (s *Server) completeHistory(ctx context.Context, user string, it *historyItem) {
	r := s.openedStream(ctx, it.URL)
	if r == nil {
		go s.completeHistoryLater(user, it.URL)
		return
	}
	s.applyMetadata(ctx, user, map[string]*streamResponse{it.URL: r})
	it.Title = cmp.Or(r.Title, it.Title)
	it.Thumbnail = cmp.Or(r.ThumbnailURL, it.Thumbnail)
	it.ChannelName = cmp.Or(r.UploaderName, it.ChannelName)
	it.ChannelURL = cmp.Or(r.UploaderURL, it.ChannelURL)
	it.ChannelAvatar = cmp.Or(r.UploaderAvatarURL, it.ChannelAvatar)
	it.Duration = cmp.Or(max(r.Duration, 0), it.Duration)
}

// completeHistoryLater waits for the page: the apps start a video from its bootstrap, and save the viewing while the
// server still reads the page itself. The page of a video that cannot be played is never kept, so it is looked up.
func (s *Server) completeHistoryLater(user, url string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, wait := range historyPageWaits {
		time.Sleep(wait)
		if r := s.openedStream(ctx, url); r != nil {
			s.applyMetadata(ctx, user, map[string]*streamResponse{url: r})
			return
		}
	}
	s.repairHistory(ctx, user, []string{url})
}

// repairListed repairs in the background the listed viewings without a title or a channel.
func (s *Server) repairListed(user string, items []historyItem) {
	var urls []string
	for _, it := range items {
		if it.ChannelName == "" || it.Title == store.FallbackTitle("", it.URL) {
			urls = append(urls, it.URL)
		}
	}
	if len(urls) == 0 || !metadataRepairs.begin("history:"+user) {
		return
	}
	go func() {
		defer metadataRepairs.end("history:" + user)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s.repairHistory(ctx, user, urls)
	}()
}

// repairHistory looks up the viewings among urls that miss their title, channel, cover or views, a few at a time. One
// without a name is looked up like a saved video, and again after an hour; one that only misses its views waits for the
// recommender's limit, which closes while YouTube refuses requests, and is left alone for a day.
func (s *Server) repairHistory(ctx context.Context, user string, urls []string) {
	now := time.Now().UnixMilli()
	rows, err := s.DB.Query(ctx, `SELECT url, unnamed FROM (SELECT url, max(watched_at) AS at, max(metadata_refreshed_at) AS refreshed,
bool_and(title = '' OR title LIKE 'YouTube video %') OR max(channel_name) = '' AS unnamed,
max(thumbnail) = '' OR max(view_count) <= 0 AS partial FROM history WHERE user_id = $1 AND url = ANY($2) GROUP BY url) h
WHERE unnamed AND refreshed < $3 OR partial AND refreshed < $4 ORDER BY unnamed DESC, at DESC LIMIT $5`,
		user, urls, now-3600*1000, now-24*3600*1000, historyRepairBatch)
	if err != nil {
		return
	}
	var missing []string
	unnamed := map[string]bool{}
	for rows.Next() {
		var url string
		var nameless bool
		if rows.Scan(&url, &nameless) == nil {
			missing = append(missing, url)
			unnamed[url] = nameless
		}
	}
	rows.Close()
	known := map[string]*streamResponse{}
	var asked []string
	for _, url := range missing {
		if r := s.openedStream(ctx, url); r != nil {
			known[url] = r
		} else if store.VideoID(url) == "" || s.rec != nil && (unnamed[url] || s.rec.limiter.TryAcquire(ctx)) {
			asked = append(asked, url)
		}
	}
	resolved, retry := s.resolveMetadata(ctx, asked)
	for url, r := range resolved {
		known[url] = r
	}
	ctx = context.WithoutCancel(ctx)
	s.applyMetadata(ctx, user, known)
	for _, url := range asked {
		if _, ok := known[url]; !ok && !slicesContains(retry, url) {
			s.DB.Exec(ctx, "UPDATE history SET metadata_refreshed_at = $3 WHERE user_id = $1 AND url = $2", user, url, now)
		}
	}
}
