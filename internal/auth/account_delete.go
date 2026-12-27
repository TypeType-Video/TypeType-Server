package auth

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var (
	ErrAccountNotFound = errors.New("account not found")
	ErrLastAdmin       = errors.New("LAST_ADMIN")
)

// userTables are the tables keyed by user_id that are cleared with a user; TestEveryUserTableIsPurged keeps this list
// in step with the schema.
var userTables = []string{"history", "favorites", "progress", "watch_later", "subscriptions", "subscription_groups", "saved_playlists",
	"search_history", "settings", "allowed_channels", "allowed_playlists", "blocked_channels", "blocked_keywords", "blocked_videos",
	"hidden_videos", "disliked_videos",
	"bug_reports", "notification_states", "notification_read_items", "push_notification_deliveries", "push_notification_seen_videos",
	"push_notification_baselines", "push_devices", "channel_notification_preferences", "password_resets", "sessions", "user_avatars",
	"user_seekbar_icons", "user_channel_interest", "user_topic_interest", "youtube_sessions", "twitch_accounts", "youtube_session_pairings",
	"youtube_takeout_import_jobs", "youtube_takeout_playlist_keys", "shorts_taste", "shorts_seen", "recommendation_feed_history",
	"recommendation_feedback", "recommendation_onboarding_preferences", "recommendation_onboarding_state", "recommender_user_settings",
	"focus_settings", "recommender_feedback", "rss_user_policies", "twitch_live_notifications",
	"twitch_live_notification_settings", "twitch_live_channel_preferences", "presence_keys", "bilibili_sessions",
	"plugin_accounts", "sponsorblock_identities", "ui_layouts"}

// purgeUser deletes the user row and every row keyed by its id. Rows that hang off another key go first.
func purgeUser(ctx context.Context, tx pgx.Tx, id string) error {
	stmts := []string{
		"DELETE FROM rss_feed_channels WHERE feed_id IN (SELECT id FROM rss_feeds WHERE user_id = $1)",
		"DELETE FROM rss_feed_services WHERE feed_id IN (SELECT id FROM rss_feeds WHERE user_id = $1)",
		"DELETE FROM rss_feeds WHERE user_id = $1",
		"DELETE FROM subscription_group_memberships WHERE user_id = $1 OR group_id IN (SELECT id FROM subscription_groups WHERE user_id = $1)",
		"DELETE FROM playlist_videos WHERE user_id = $1",
		"DELETE FROM playlists WHERE user_id = $1",
	}
	for _, t := range userTables {
		stmts = append(stmts, "DELETE FROM "+t+" WHERE user_id = $1")
	}
	stmts = append(stmts, "DELETE FROM users WHERE id = $1")
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q, id); err != nil {
			return err
		}
	}
	return nil
}

// DeletedAccount is what a deletion removed and callers may still hold in memory.
type DeletedAccount struct {
	UserIDs    []string
	SessionIDs []string
}

// DeleteAccount removes an account with every profile under it. The last administrator cannot leave the instance
// without one.
func (p *Profiles) DeleteAccount(ctx context.Context, owner string) (DeletedAccount, error) {
	var out DeletedAccount
	tx, err := p.db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	var role string
	err = tx.QueryRow(ctx, "SELECT role FROM users WHERE id = $1 FOR UPDATE", owner).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrAccountNotFound
	}
	if err != nil {
		return out, err
	}
	if role == "admin" {
		var others bool
		q := "SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin' AND id <> $1 AND NOT suspended AND id NOT IN " +
			"(SELECT profile_id FROM profile_accounts WHERE owner_user_id = $1))"
		if err := tx.QueryRow(ctx, q, owner).Scan(&others); err != nil {
			return out, err
		}
		if !others {
			return out, ErrLastAdmin
		}
	}
	rows, err := tx.Query(ctx, "SELECT profile_id FROM profile_accounts WHERE owner_user_id = $1 AND profile_id <> $1", owner)
	if err != nil {
		return out, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return out, err
	}
	out.UserIDs = append([]string{owner}, ids...)
	rows, err = tx.Query(ctx, "SELECT id FROM sessions WHERE user_id = ANY($1)", out.UserIDs)
	if err != nil {
		return out, err
	}
	if out.SessionIDs, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return out, err
	}
	for _, id := range out.UserIDs {
		if err := purgeUser(ctx, tx, id); err != nil {
			return out, err
		}
	}
	if _, err := tx.Exec(ctx, "DELETE FROM profile_accounts WHERE owner_user_id = $1", owner); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}
