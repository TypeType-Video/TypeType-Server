package api

import (
	"context"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

const neverAgainQuery = `WITH asked AS (SELECT url, video_key(url) AS key, short FROM unnest($2::text[], $3::bigint[]) AS a (url, short)),
refused AS (SELECT video_key(video_url) AS key FROM recommender_feedback WHERE user_id = $1 AND kind = 'video' AND video_url IS NOT NULL
UNION SELECT video_key(video_url) FROM disliked_videos WHERE user_id = $1)
SELECT url, refused FROM (SELECT a.url, EXISTS (SELECT 1 FROM refused r WHERE r.key = a.key) AS refused,
EXISTS (SELECT 1 FROM history h WHERE h.user_id = $1 AND video_key(h.url) = a.key)
OR EXISTS (SELECT 1 FROM progress p WHERE p.user_id = $1 AND video_key(p.video_url) = a.key AND p.position > 0)
OR EXISTS (SELECT 1 FROM shorts_seen s WHERE s.user_id = $1 AND s.short = a.short) AS seen FROM asked a) v WHERE refused OR seen`

// neverAgain holds the videos not to propose to this person anymore: true for a refused one, false for one watched,
// which may still be resumed. Everything that proposes videos asks it last, whatever was prepared before.
func (s *Server) neverAgain(ctx context.Context, user string, videos []youtube.VideoItem) (map[string]bool, error) {
	out := map[string]bool{}
	if user == "" || isGuest(user) || len(videos) == 0 {
		return out, nil
	}
	urls, shorts := make([]string, len(videos)), make([]int64, len(videos))
	for i, v := range videos {
		urls[i], shorts[i] = v.URL, int64(recommend.ShortKey(v.URL))
	}
	rows, err := s.DB.Query(ctx, neverAgainQuery, user, urls, shorts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var url string
		var refused bool
		if err := rows.Scan(&url, &refused); err != nil {
			return nil, err
		}
		out[url] = refused
	}
	return out, rows.Err()
}

// unseen leaves out what neverAgain holds.
func (s *Server) unseen(ctx context.Context, user string, videos []youtube.VideoItem) ([]youtube.VideoItem, error) {
	never, err := s.neverAgain(ctx, user, videos)
	if err != nil || len(never) == 0 {
		return videos, err
	}
	kept := make([]youtube.VideoItem, 0, len(videos))
	for _, v := range videos {
		if _, gone := never[v.URL]; !gone {
			kept = append(kept, v)
		}
	}
	return kept, nil
}
