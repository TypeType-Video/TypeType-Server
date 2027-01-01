package plugins

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"time"
)

const (
	maxHistoryPage     = 50
	defaultHistoryPage = 25
	historyTimeout     = 5 * time.Second
)

const (
	historyDenied      = "permission_denied"
	historyLimited     = "rate_limited"
	historyBadRequest  = "bad_request"
	historyOff         = "history_off"
	historyUnavailable = "unavailable"
)

var historyErrors = []string{historyDenied, historyLimited, historyBadRequest, historyOff, historyUnavailable}

// HistoryRequest asks for one page of the user's watch history, newest first. Cursor comes from the page before.
type HistoryRequest struct {
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// HistoryItem is one viewing. Durations and the progress are in milliseconds, WatchedAt is a Unix time in
// milliseconds.
type HistoryItem struct {
	VideoURL    string `json:"videoUrl"`
	Title       string `json:"title"`
	ChannelName string `json:"channelName,omitempty"`
	ChannelURL  string `json:"channelUrl,omitempty"`
	Thumbnail   string `json:"thumbnailUrl,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	ProgressMs  int64  `json:"progressMs,omitempty"`
	WatchedAt   int64  `json:"watchedAt"`
}

// HistoryPage is one page, or the reason there is none. No NextCursor means the history ends here.
type HistoryPage struct {
	Items      []HistoryItem `json:"items,omitempty"`
	NextCursor string        `json:"nextCursor,omitempty"`
	Error      *PluginReport `json:"error,omitempty"`
}

func noHistory(code, detail string) HistoryPage {
	return HistoryPage{Error: &PluginReport{Code: code, Detail: detail}}
}

// readHistory serves tt_history. The cursor only says where the last page ended: whose history it is always comes
// from the session, so a cursor kept after a withdrawn permission, or taken from another user, opens nothing.
func readHistory(ctx context.Context, s *callState, sess *session, req HistoryRequest) HistoryPage {
	m, plugin, user := sess.m, sess.key.plugin, sess.key.user
	p := m.ByID(plugin)
	if p == nil {
		return noHistory(historyDenied, "the plugin is no longer in service")
	}
	refuse := func(code, detail string) HistoryPage {
		p.usage.note(PermHistory, true)
		return noHistory(code, detail)
	}
	switch {
	case !p.Policy().Grants(PermHistory):
		return refuse(historyDenied, "the admin does not let this plugin read the history")
	case !m.links.allows(plugin, user, PermHistory):
		return refuse(historyDenied, "the user has not accepted that this plugin reads their history")
	case !p.usage.allow(PermHistory, user, time.Now()):
		return refuse(historyLimited, "too many history pages this minute")
	}
	at, id, ok := parseCursor(req.Cursor)
	if !ok {
		return refuse(historyBadRequest, "cursor is not one this server gave")
	}
	limit := req.Limit
	if limit <= 0 {
		limit = defaultHistoryPage
	}
	limit = min(limit, maxHistoryPage)
	p.usage.note(PermHistory, false)
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	page, err := m.history(ctx, user, at, id, limit)
	if err != nil {
		m.log.Warn("plugin_history", "plugin", plugin, "err", err)
		return noHistory(historyUnavailable, "the history cannot be read now")
	}
	return page
}

func cursorOf(at int64, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at, 10) + "." + id))
}

func parseCursor(c string) (at int64, id string, ok bool) {
	if c == "" {
		return 1<<63 - 1, "", true
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || len(b) > 200 {
		return 0, "", false
	}
	a, id, found := strings.Cut(string(b), ".")
	at, err = strconv.ParseInt(a, 10, 64)
	return at, id, found && err == nil
}

// history reads one page, or history_off when the user turned their watch history off.
func (s *store) history(ctx context.Context, user string, at int64, id string, limit int) (HistoryPage, error) {
	var off bool
	err := s.db.QueryRow(ctx, "SELECT COALESCE((SELECT disable_watch_history FROM settings WHERE user_id = $1), FALSE)", user).Scan(&off)
	if err != nil {
		return HistoryPage{}, err
	}
	if off {
		return noHistory(historyOff, "the user turned their watch history off"), nil
	}
	rows, err := s.db.Query(ctx, `SELECT h.id, h.url, h.title, h.channel_name, h.channel_url, h.thumbnail, h.duration,
GREATEST(h.progress * 1000, COALESCE(p.position, 0)), h.watched_at FROM history h LEFT JOIN progress p ON p.user_id = h.user_id AND p.video_url = h.url
WHERE h.user_id = $1 AND (h.watched_at, h.id) < ($2, $3) ORDER BY h.watched_at DESC, h.id DESC LIMIT $4`, user, at, id, limit+1)
	if err != nil {
		return HistoryPage{}, err
	}
	defer rows.Close()
	page := HistoryPage{Items: []HistoryItem{}}
	var lastID string
	for rows.Next() {
		if len(page.Items) == limit {
			page.NextCursor = cursorOf(page.Items[limit-1].WatchedAt, lastID)
			break
		}
		var it HistoryItem
		var seconds int64
		if err := rows.Scan(&lastID, &it.VideoURL, &it.Title, &it.ChannelName, &it.ChannelURL, &it.Thumbnail, &seconds, &it.ProgressMs, &it.WatchedAt); err != nil {
			return HistoryPage{}, err
		}
		it.DurationMs = max(seconds, 0) * 1000
		it.Thumbnail = PublicImage(it.Thumbnail)
		page.Items = append(page.Items, it)
	}
	rows.Close()
	return page, rows.Err()
}
