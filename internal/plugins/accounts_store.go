package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// accountRow is one user's link to one plugin: their settings as they typed them, their secrets sealed, and what they
// accepted that it receives.
type accountRow struct {
	User      string
	Plugin    string
	Settings  map[string]any
	Sealed    string
	EnabledAt int64
	Accepted  []string
}

func (s *store) account(ctx context.Context, user, plugin string) (*accountRow, error) {
	r := &accountRow{User: user, Plugin: plugin}
	var settings []byte
	err := s.db.QueryRow(ctx, "SELECT settings, secrets, enabled_at, accepted FROM plugin_accounts WHERE user_id = $1 AND plugin_id = $2",
		user, plugin).Scan(&settings, &r.Sealed, &r.EnabledAt, &r.Accepted)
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
	_, err := s.db.Exec(ctx, `INSERT INTO plugin_accounts (user_id, plugin_id, settings, secrets, enabled_at, updated_at, accepted)
VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (user_id, plugin_id) DO UPDATE SET settings = $3, secrets = $4, updated_at = $6, accepted = $7`,
		r.User, r.Plugin, settings, r.Sealed, r.EnabledAt, now, r.Accepted)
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

func (s *store) suspendedAccounts(ctx context.Context) ([]string, error) {
	rows, err := s.db.Query(ctx, "SELECT DISTINCT a.user_id FROM plugin_accounts a JOIN users u ON u.id = a.user_id WHERE u.suspended")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// accountLinks lists, for each plugin, the users who turned it on and what they accepted. A suspended user reaches
// no plugin.
func (s *store) accountLinks(ctx context.Context) (map[string]map[string][]string, error) {
	rows, err := s.db.Query(ctx, `SELECT a.plugin_id, a.user_id, a.accepted FROM plugin_accounts a LEFT JOIN users u ON u.id = a.user_id
WHERE NOT COALESCE(u.suspended, FALSE)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string][]string{}
	for rows.Next() {
		var plugin, user string
		var accepted []string
		if err := rows.Scan(&plugin, &user, &accepted); err != nil {
			return nil, err
		}
		if out[plugin] == nil {
			out[plugin] = map[string][]string{}
		}
		out[plugin][user] = accepted
	}
	return out, rows.Err()
}
