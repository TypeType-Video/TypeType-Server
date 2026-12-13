package api

import (
	"context"
	"net/http"
	"time"

	"typetype.dev/server/internal/httpx"
)

// A like is a row of favorites and a dislike one of disliked_videos. They live on this server only: YouTube is never
// told. An imported like can meet an older dislike of the same video, and wins.
const dislikedVideos = `SELECT d.video_url, d.disliked_at FROM disliked_videos d WHERE d.user_id = $1
AND NOT EXISTS (SELECT 1 FROM favorites f WHERE f.user_id = d.user_id AND f.video_url = d.video_url) ORDER BY d.disliked_at DESC`

type dislikedItem struct {
	VideoURL   string `json:"videoUrl"`
	DislikedAt int64  `json:"dislikedAt"`
}

func (s *Server) dislikeRoutes(rt *Router) {
	rt.Handle("GET", "/dislikes", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		items, err := s.dislikes(r.Context(), user)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusOK, items)
	}))
	rt.Handle("POST", "/dislikes/{videoUrl...}", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		it := dislikedItem{VideoURL: urlTail(r, "videoUrl"), DislikedAt: time.Now().UnixMilli()}
		if it.VideoURL == "" {
			plain(w, r, http.StatusBadRequest, "Missing videoUrl")
			return
		}
		if _, err := s.DB.Exec(r.Context(), `WITH unliked AS (DELETE FROM favorites WHERE user_id = $1 AND video_url = $2)
INSERT INTO disliked_videos (user_id, video_url, disliked_at) VALUES ($1, $2, $3)
ON CONFLICT (user_id, video_url) DO UPDATE SET disliked_at = EXCLUDED.disliked_at`, user, it.VideoURL, it.DislikedAt); err != nil {
			s.fail(w, r, err)
			return
		}
		httpx.JSON(w, http.StatusCreated, it)
	}))
	rt.Handle("DELETE", "/dislikes/{videoUrl...}", s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
		s.deleteRow(w, r, "DELETE FROM disliked_videos WHERE user_id = $1 AND video_url = $2", user, urlTail(r, "videoUrl"))
	}))
}

func (s *Server) dislikes(ctx context.Context, user string) ([]dislikedItem, error) {
	rows, err := s.DB.Query(ctx, dislikedVideos, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dislikedItem{}
	for rows.Next() {
		var it dislikedItem
		if err := rows.Scan(&it.VideoURL, &it.DislikedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}
