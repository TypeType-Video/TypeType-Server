package api

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// exitMemory keeps, across restarts, what tells whether YouTube accepts the exit: the last video played, without who
// played it, and the last VPN server YouTube accepted.
type exitMemory struct {
	db          *pgxpool.Pool
	video, exit string
}

func (m *exitMemory) load(ctx context.Context) (video, exit string) {
	if m == nil || m.db == nil {
		return "", ""
	}
	if m.db.QueryRow(ctx, "SELECT last_video, accepted_exit FROM youtube_exit WHERE id = 1").Scan(&video, &exit) != nil {
		return "", ""
	}
	m.video, m.exit = video, exit
	return video, exit
}

func (m *exitMemory) save(ctx context.Context, video, exit string) error {
	if m == nil || m.db == nil || video == m.video && exit == m.exit {
		return nil
	}
	_, err := m.db.Exec(ctx, `INSERT INTO youtube_exit (id, last_video, accepted_exit, updated_at) VALUES (1, $1, $2, $3)
ON CONFLICT (id) DO UPDATE SET last_video = EXCLUDED.last_video, accepted_exit = EXCLUDED.accepted_exit, updated_at = EXCLUDED.updated_at`,
		video, exit, time.Now().UnixMilli())
	if err == nil {
		m.video, m.exit = video, exit
	}
	return err
}
