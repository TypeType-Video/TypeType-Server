package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var ErrSuspended = errors.New("account suspended")

const accountUsers = `SELECT $1 UNION SELECT profile_id FROM profile_accounts
WHERE owner_user_id = COALESCE((SELECT owner_user_id FROM profile_accounts WHERE profile_id = $1), $1)`

// SetSuspended changes the whole account of id, profiles included, and ends its sessions when it suspends it.
func (s *Service) SetSuspended(ctx context.Context, id string, on bool) (bool, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, "UPDATE users SET suspended = $2, updated_at = $3 WHERE id IN ("+accountUsers+")", id, on, nowMs())
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	var ended []string
	if on {
		rows, err := tx.Query(ctx, "UPDATE sessions SET revoked_at = $2 WHERE revoked_at IS NULL AND user_id IN ("+accountUsers+") RETURNING id", id, nowMs())
		if err != nil {
			return false, err
		}
		if ended, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	s.Forget(ended...)
	return true, nil
}

// SameAccount tells whether two users are the same person, under any of their profiles.
func (s *Service) SameAccount(ctx context.Context, a, b string) (bool, error) {
	var same bool
	err := s.db.QueryRow(ctx, "SELECT $2 IN ("+accountUsers+")", a, b).Scan(&same)
	return same, err
}

func (s *Service) suspended(ctx context.Context, id string) (bool, error) {
	var on bool
	err := s.db.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE suspended AND id IN ("+accountUsers+"))", id).Scan(&on)
	return on, err
}
