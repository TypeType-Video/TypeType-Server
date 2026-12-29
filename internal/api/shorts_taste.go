package api

import (
	"context"
	"net/http"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/store"
)

// The Shorts taste of a person is one row: it is read whole for each page, and a row for each Short played would be
// millions of them on a busy server.
func (s *Server) shortsTaste(ctx context.Context, user string) (*recommend.ShortsTaste, bool) {
	var raw []byte
	t := recommend.NewShortsTaste()
	err := s.DB.QueryRow(ctx, "SELECT taste FROM shorts_taste WHERE user_id = $1", user).Scan(&raw)
	if err != nil || !unpack(string(raw), t) {
		return recommend.NewShortsTaste(), false
	}
	return t, true
}

// learnShorts adds viewings to the kept taste. The viewings themselves stay only for a recommender that chooses from
// them.
func (s *Server) learnShorts(ctx context.Context, user string, played []recommend.ShortWatch, start func(*recommend.ShortsTaste), guided bool, now int64) (*recommend.ShortsTaste, error) {
	return s.changeShortsTaste(ctx, user, now, func(t *recommend.ShortsTaste) bool {
		if t.Turn == 0 {
			start(t)
		}
		for _, w := range played {
			t.Learn(w)
		}
		if guided {
			t.Keep(played)
		} else {
			t.Last, t.Memory = nil, nil
		}
		return true
	})
}

// dropShortViewings leaves the taste without the viewings and what was made of them, for someone who no longer lets a
// recommender choose.
func (s *Server) dropShortViewings(ctx context.Context, user string) error {
	_, err := s.changeShortsTaste(ctx, user, time.Now().UnixMilli(), func(t *recommend.ShortsTaste) bool {
		had := len(t.Last) > 0 || t.Memory != nil
		t.Last, t.Memory = nil, nil
		return had
	})
	s.Cache.Delete(ctx, wantedKey(user))
	return err
}

// changeShortsTaste has one writer at a time: a phone and a browser may both be playing. Nothing is written when change
// says nothing did.
func (s *Server) changeShortsTaste(ctx context.Context, user string, now int64, change func(*recommend.ShortsTaste) bool) (*recommend.ShortsTaste, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('shorts_taste'), hashtext($1))", user); err != nil {
		return nil, err
	}
	var raw []byte
	t := recommend.NewShortsTaste()
	if err := tx.QueryRow(ctx, "SELECT taste FROM shorts_taste WHERE user_id = $1", user).Scan(&raw); err != nil && !isNoRows(err) {
		return nil, err
	}
	if len(raw) > 0 && !unpack(string(raw), t) {
		t = recommend.NewShortsTaste()
	}
	if !change(t) {
		return t, nil
	}
	packed, err := pack(t)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO shorts_taste (user_id, taste, updated_at) VALUES ($1, $2, $3)
ON CONFLICT (user_id) DO UPDATE SET taste = EXCLUDED.taste, updated_at = EXCLUDED.updated_at`, user, []byte(packed), now); err != nil {
		return nil, err
	}
	if len(t.New) > 0 {
		if _, err := tx.Exec(ctx, "INSERT INTO shorts_seen (user_id, short) SELECT $1, unnest($2::bigint[]) ON CONFLICT DO NOTHING", user, t.New); err != nil {
			return nil, err
		}
	}
	return t, tx.Commit(ctx)
}

func (s *Server) forgetShorts(w http.ResponseWriter, r *http.Request, user string) {
	for _, table := range []string{"shorts_taste", "shorts_seen"} {
		if _, err := s.DB.Exec(r.Context(), "DELETE FROM "+table+" WHERE user_id = $1", user); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.Cache.Delete(r.Context(), wantedKey(user))
	w.WriteHeader(http.StatusNoContent)
}

// shortsUnlearned tells whether the person wants nothing kept of the Shorts they watch.
func (s *Server) shortsUnlearned(ctx context.Context, user string) (bool, error) {
	st, err := store.GetSettings(ctx, s.DB, user)
	return st.DisableWatchHistory || !st.ShortsLearning, err
}
