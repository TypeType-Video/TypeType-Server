package api

import (
	"context"

	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/youtube"
)

// watchedAfter are the videos watched since a page was built, and whether each was finished.
func (s *Server) watchedAfter(ctx context.Context, user string, at int64) map[string]bool {
	if at <= 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, `SELECT h.url, h.duration > 0 AND GREATEST(h.progress, COALESCE(p.position, 0) / 1000) * 100 >= h.duration * 95
FROM (SELECT url, duration, progress FROM history WHERE user_id = $1 AND watched_at > $2 ORDER BY watched_at DESC, id DESC LIMIT 400) h
LEFT JOIN progress p ON p.user_id = $1 AND p.video_url = h.url`, user, at)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var url string
		var finished bool
		if rows.Scan(&url, &finished) == nil {
			out[url] = finished
		}
	}
	return out
}

// withoutWatched takes out of a page the videos in gone, and leaves a watched one only in the rows made for it: the one
// that resumes it, and the one that proposes it again unless it was watched since the page was built, which seen tells.
func withoutWatched(items []youtube.VideoItem, rows []recommender.Row, gone, seen map[string]bool) ([]youtube.VideoItem, []recommender.Row) {
	if len(gone)+len(seen) == 0 {
		return items, rows
	}
	shown := map[string]bool{}
	left := make([]recommender.Row, len(rows))
	for i, row := range rows {
		var urls []string
		for _, u := range row.VideoURLs {
			since, watched := seen[u]
			if gone[u] || watched && row.Reason != "continue" && (row.Reason != "watch_again" || since) {
				continue
			}
			urls = append(urls, u)
			shown[u] = true
		}
		row.VideoURLs = urls
		left[i] = row
	}
	kept := []youtube.VideoItem{}
	for _, v := range items {
		if _, watched := seen[v.URL]; !gone[v.URL] && (!watched || shown[v.URL]) {
			kept = append(kept, v)
		}
	}
	return kept, left
}
