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

// withoutWatched takes the videos watched since a page was built out of it; those left halfway stay in the row that
// resumes them.
func withoutWatched(items []youtube.VideoItem, rows []recommender.Row, watched map[string]bool) ([]youtube.VideoItem, []recommender.Row) {
	if len(watched) == 0 {
		return items, rows
	}
	resumed := map[string]bool{}
	left := make([]recommender.Row, len(rows))
	for i, row := range rows {
		var urls []string
		for _, u := range row.VideoURLs {
			finished, seen := watched[u]
			resume := row.Reason == "continue" && !finished
			if resume {
				resumed[u] = true
			}
			if !seen || resume {
				urls = append(urls, u)
			}
		}
		row.VideoURLs = urls
		left[i] = row
	}
	kept := []youtube.VideoItem{}
	for _, v := range items {
		if _, seen := watched[v.URL]; !seen || resumed[v.URL] {
			kept = append(kept, v)
		}
	}
	return kept, left
}
