package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// accountRow is one user's link to one plugin: their settings as they typed them, and their secrets sealed.
type accountRow struct {
	User      string
	Plugin    string
	Settings  map[string]any
	Sealed    string
	EnabledAt int64
}

func (s *store) account(ctx context.Context, user, plugin string) (*accountRow, error) {
	r := &accountRow{User: user, Plugin: plugin}
	var settings []byte
	err := s.db.QueryRow(ctx, "SELECT settings, secrets, enabled_at FROM plugin_accounts WHERE user_id = $1 AND plugin_id = $2",
		user, plugin).Scan(&settings, &r.Sealed, &r.EnabledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(settings, &r.Settings) != nil || r.Settings == nil {
		r.Settings = map[string]any{}
	}
	return r, nil
}

func (s *store) putAccount(ctx context.Context, r *accountRow) error {
	settings, _ := json.Marshal(r.Settings)
	now := time.Now().UnixMilli()
	if r.EnabledAt == 0 {
		r.EnabledAt = now
	}
	_, err := s.db.Exec(ctx, `INSERT INTO plugin_accounts (user_id, plugin_id, settings, secrets, enabled_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (user_id, plugin_id) DO UPDATE SET settings = $3, secrets = $4, updated_at = $6`,
		r.User, r.Plugin, settings, r.Sealed, r.EnabledAt, now)
	return err
}

func (s *store) dropAccount(ctx context.Context, user, plugin string) error {
	_, err := s.db.Exec(ctx, "DELETE FROM plugin_accounts WHERE user_id = $1 AND plugin_id = $2", user, plugin)
	return err
}

func (s *store) dropPluginAccounts(ctx context.Context, plugin string) error {
	_, err := s.db.Exec(ctx, "DELETE FROM plugin_accounts WHERE plugin_id = $1", plugin)
	return err
}

// accountLinks lists, for each plugin, the users who turned it on.
func (s *store) accountLinks(ctx context.Context) (map[string]map[string]bool, error) {
	rows, err := s.db.Query(ctx, "SELECT plugin_id, user_id FROM plugin_accounts")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]bool{}
	for rows.Next() {
		var plugin, user string
		if err := rows.Scan(&plugin, &user); err != nil {
			return nil, err
		}
		if out[plugin] == nil {
			out[plugin] = map[string]bool{}
		}
		out[plugin][user] = true
	}
	return out, rows.Err()
}
