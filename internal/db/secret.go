package db

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SigningSecret is the key of an instance that sets no JWT_SECRET. It is drawn once and kept: a new one at every start
// refused the live links and the logins handed out before the restart.
func SigningSecret(ctx context.Context, pool *pgxpool.Pool) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	if _, err := pool.Exec(ctx, "INSERT INTO instance_secrets (name, value, created_at) VALUES ('signing', $1, $2) ON CONFLICT (name) DO NOTHING",
		hex.EncodeToString(b), time.Now().UnixMilli()); err != nil {
		return "", err
	}
	var secret string
	err := pool.QueryRow(ctx, "SELECT value FROM instance_secrets WHERE name = 'signing'").Scan(&secret)
	return secret, err
}
