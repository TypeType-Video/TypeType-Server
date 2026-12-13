package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"typetype.dev/server/internal/recommender"
)

// The rows a video can be hidden from. Neither says anything about taste: the recommender never reads them.
const (
	hiddenFromContinue      = "continue"
	hiddenFromSubscriptions = "subscriptions"
)

func (s *Server) hiddenVideoRoutes(rt *Router) {
	rt.Handle("PUT", "/hidden-videos", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		var req struct {
			URL    string `json:"url"`
			Place  string `json:"place"`
			Hidden *bool  `json:"hidden"`
		}
		if !decodeOr(w, r, &req, "Invalid request body") {
			return
		}
		req.URL = strings.TrimSpace(req.URL)
		if req.URL == "" || req.Hidden == nil || req.Place != hiddenFromContinue && req.Place != hiddenFromSubscriptions {
			plain(w, r, http.StatusBadRequest, "Invalid request body")
			return
		}
		var err error
		if *req.Hidden {
			_, err = s.DB.Exec(r.Context(), `INSERT INTO hidden_videos (user_id, place, video_url, hidden_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, place, video_url) DO UPDATE SET hidden_at = EXCLUDED.hidden_at`, user, req.Place, req.URL, time.Now().UnixMilli())
		} else {
			_, err = s.DB.Exec(r.Context(), "DELETE FROM hidden_videos WHERE user_id = $1 AND place = $2 AND video_url = $3", user, req.Place, req.URL)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
}

// hiddenVideos maps the key of every video the user hid from a row to the time they did.
func (s *Server) hiddenVideos(ctx context.Context, user, place string) (map[string]int64, error) {
	type result struct {
		at  map[string]int64
		err error
	}
	res := memoized("hidden\x00"+place+"\x00"+user, func() (result, bool) {
		rows, err := s.DB.Query(ctx, "SELECT video_url, hidden_at FROM hidden_videos WHERE user_id = $1 AND place = $2", user, place)
		if err != nil {
			return result{nil, err}, false
		}
		defer rows.Close()
		at := map[string]int64{}
		for rows.Next() {
			var u string
			var t int64
			if err := rows.Scan(&u, &t); err != nil {
				return result{nil, err}, false
			}
			at[videoKey(u)] = max(at[videoKey(u)], t)
		}
		return result{at, rows.Err()}, rows.Err() == nil
	})
	return res.at, res.err
}

// markContinueHidden flags the entries the user took out of Continue watching. A later viewing makes a newer entry,
// which is not flagged: playing the video again brings it back.
func (s *Server) markContinueHidden(ctx context.Context, user string, items []historyItem) error {
	hidden, err := s.hiddenVideos(ctx, user, hiddenFromContinue)
	if err != nil || len(hidden) == 0 {
		return err
	}
	for i := range items {
		at, ok := hidden[videoKey(items[i].URL)]
		items[i].HiddenFromContinue = ok && at >= items[i].WatchedAt
	}
	return nil
}

// withoutContinueHidden drops the hidden videos from the recommender's own row of videos in progress, and the rows
// left empty.
func (s *Server) withoutContinueHidden(ctx context.Context, user string, rows []recommender.Row) ([]recommender.Row, error) {
	hidden, err := s.hiddenVideos(ctx, user, hiddenFromContinue)
	if err != nil || len(hidden) == 0 {
		return rows, err
	}
	out := []recommender.Row{}
	for _, row := range rows {
		if row.Reason == "continue" {
			var urls []string
			for _, u := range row.VideoURLs {
				if at, ok := hidden[videoKey(u)]; !ok || s.watchedSince(ctx, user, u, at) {
					urls = append(urls, u)
				}
			}
			row.VideoURLs = urls
		}
		if len(row.VideoURLs) > 0 {
			out = append(out, row)
		}
	}
	return out, nil
}

func (s *Server) watchedSince(ctx context.Context, user, url string, at int64) bool {
	var seen bool
	err := s.DB.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM history WHERE user_id = $1 AND url = $2 AND watched_at > $3)", user, url, at).Scan(&seen)
	return err == nil && seen
}
