package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"typetype.dev/server/internal/youtube"
)

// aiLabels holds the YouTube videos whose watch page carried the AI label when someone on this server opened them.
// YouTube shows the label only on the watch page, so a list can hide only the videos opened here before; asking each
// listed video's page would cost a request per item. The set is read once from the base and kept in memory: a video
// key is a few dozen bytes, and lists check every item against it.
type aiLabels struct {
	mu     sync.RWMutex
	loaded bool
	keys   map[string]struct{}
}

func (a *aiLabels) load(ctx context.Context, db *pgxpool.Pool) error {
	a.mu.RLock()
	loaded := a.loaded
	a.mu.RUnlock()
	if loaded {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loaded {
		return nil
	}
	rows, err := db.Query(ctx, `SELECT video_id FROM youtube_ai_labels`)
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		keys[aiLabelKey(id)] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	a.keys, a.loaded = keys, true
	return nil
}

func (a *aiLabels) has(key string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	_, ok := a.keys[key]
	return ok
}

func (a *aiLabels) set(key string, labeled bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.loaded {
		return
	}
	if labeled {
		a.keys[key] = struct{}{}
	} else {
		delete(a.keys, key)
	}
}

func (a *aiLabels) forget() {
	a.mu.Lock()
	a.keys, a.loaded = nil, false
	a.mu.Unlock()
}

func aiLabelKey(id string) string { return videoKey(youtube.WatchURL(id)) }

func (s *Server) aiLabelsOn(ctx context.Context) bool {
	st, err := s.Admin.Get(ctx)
	return err == nil && st.AILabelsEnabled
}

// observeAILabel keeps what a freshly read watch page says; a label the creator removed is dropped the same way.
func (s *Server) observeAILabel(ctx context.Context, id string, labeled bool) {
	if !s.aiLabelsOn(ctx) {
		return
	}
	if err := s.aiLabels.load(ctx, s.DB); err != nil {
		s.Log.Warn("ai labels load", "err", err)
		return
	}
	key := aiLabelKey(id)
	if s.aiLabels.has(key) == labeled {
		return
	}
	var err error
	if labeled {
		_, err = s.DB.Exec(ctx, `INSERT INTO youtube_ai_labels (video_id, seen_at) VALUES ($1, $2)
ON CONFLICT (video_id) DO UPDATE SET seen_at = EXCLUDED.seen_at`, id, time.Now().UnixMilli())
	} else {
		_, err = s.DB.Exec(ctx, `DELETE FROM youtube_ai_labels WHERE video_id = $1`, id)
	}
	if err != nil {
		s.Log.Warn("ai label write", "videoId", id, "err", err)
		return
	}
	s.aiLabels.set(key, labeled)
}

// clearAILabels runs when the administrator turns the labels off: the server keeps none it no longer uses.
func (s *Server) clearAILabels(ctx context.Context) error {
	s.aiLabels.forget()
	_, err := s.DB.Exec(ctx, `DELETE FROM youtube_ai_labels`)
	return err
}

// withoutAILabeled adds the AI label to a hidden filter when the administrator keeps labels and the user hides them.
func (s *Server) withoutAILabeled(r *http.Request, user string, hidden func(youtube.VideoItem) bool) func(youtube.VideoItem) bool {
	if user == "" || strings.HasPrefix(user, "guest:") {
		return hidden
	}
	if st, err := s.settings(r, user); err != nil || !st.HideAILabeledVideos || !s.aiLabelsOn(r.Context()) {
		return hidden
	}
	if s.aiLabels.load(r.Context(), s.DB) != nil {
		return hidden
	}
	return func(v youtube.VideoItem) bool { return hidden(v) || s.aiLabels.has(videoKey(v.URL)) }
}

// listFilter is blockedFilter for lists, which also leave out the videos labeled as AI when the user asks it.
func (s *Server) listFilter(r *http.Request, user string) (func(youtube.VideoItem) bool, error) {
	blocked, err := s.blockedFilter(r, user)
	if err != nil {
		return nil, err
	}
	return s.withoutAILabeled(r, user, blocked), nil
}
