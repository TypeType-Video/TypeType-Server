package api

import (
	"context"

	"github.com/jackc/pgx/v5"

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

// finishedToResume are the videos of the rows that resume one, and that the person finished or marked as watched, by the
// same rule as the clients.
func (s *Server) finishedToResume(ctx context.Context, user string, rows []recommender.Row) ([]string, error) {
	var urls []string
	for _, row := range rows {
		if row.Reason == "continue" {
			urls = append(urls, row.VideoURLs...)
		}
	}
	if len(urls) == 0 {
		return nil, nil
	}
	found, err := s.DB.Query(ctx, `SELECT DISTINCT url FROM (
SELECT h.url, h.duration, GREATEST(h.progress, COALESCE(p.position, 0) / 1000) AS at, COALESCE(c.watched_threshold_percent, 0) AS threshold
FROM history h LEFT JOIN progress p ON p.user_id = h.user_id AND p.video_url = h.url LEFT JOIN settings c ON c.user_id = h.user_id
WHERE h.user_id = $1 AND h.url = ANY($2) AND h.duration > 0) v
WHERE CASE WHEN threshold >= 50 THEN at * 100 >= duration * threshold WHEN duration > 60 THEN at >= duration - 60 ELSE at * 10 >= duration * 9 END`, user, urls)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(found, pgx.RowTo[string])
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
