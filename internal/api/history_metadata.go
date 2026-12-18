package api

import (
	"cmp"
	"context"
	"time"

	"typetype.dev/server/internal/store"
)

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

// repairHistory looks up the viewings among urls that miss their title, channel, cover or views, a few at a time and
// under the limit of the recommender's own requests. One that stays incomplete is left alone for a day.
func (s *Server) repairHistory(ctx context.Context, user string, urls []string) {
	now := time.Now().UnixMilli()
	rows, err := s.DB.Query(ctx, `SELECT url, max(title) FROM history WHERE user_id = $1 AND url = ANY($2) GROUP BY url
HAVING max(metadata_refreshed_at) < $3 AND (bool_and(title = '' OR title LIKE 'YouTube video %') OR max(channel_name) = ''
OR max(thumbnail) = '' OR max(view_count) <= 0)
ORDER BY bool_and(title = '' OR title LIKE 'YouTube video %') DESC, max(watched_at) DESC LIMIT $4`, user, urls, now-24*3600*1000, historyRepairBatch)
	if err != nil {
		return
	}
	var missing []string
	for rows.Next() {
		var url, title string
		if rows.Scan(&url, &title) == nil {
			missing = append(missing, url)
		}
	}
	rows.Close()
	known := map[string]*streamResponse{}
	var asked []string
	for _, url := range missing {
		if r := s.openedStream(ctx, url); r != nil {
			known[url] = r
		} else if store.VideoID(url) == "" || s.rec != nil && s.rec.limiter.TryAcquire(ctx) {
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
