package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/plugins"
)

const (
	sessionInactivity = 5 * time.Minute
	presenceTTL       = 2 * time.Minute
)

type nowPlaying struct {
	VideoURL    string  `json:"videoUrl"`
	Title       string  `json:"title"`
	Thumbnail   *string `json:"thumbnail"`
	ChannelName *string `json:"channelName"`
	PositionMs  int64   `json:"positionMs"`
	DurationMs  *int64  `json:"durationMs"`
	Paused      bool    `json:"paused"`
	UpdatedAt   int64   `json:"updatedAt"`
}

type activeSession struct {
	ID             string      `json:"id"`
	UserID         string      `json:"userId"`
	ClientName     *string     `json:"clientName"`
	ClientVersion  *string     `json:"clientVersion"`
	DeviceID       *string     `json:"deviceId"`
	DeviceName     *string     `json:"deviceName"`
	DeviceType     *string     `json:"deviceType"`
	UserAgent      *string     `json:"userAgent"`
	LastActivityAt int64       `json:"lastActivityAt"`
	LastPlaybackAt *int64      `json:"lastPlaybackAt"`
	NowPlaying     *nowPlaying `json:"nowPlaying"`
}

// activity keeps who is connected and what plays, in memory only, as ActiveSessionService and PresenceService do:
// the admin view of active sessions and the presence of a user are lost on restart by design.
type activity struct {
	mu       sync.Mutex
	sessions map[string]*activeSession
	presence map[string]nowPlaying
}

func newActivity() *activity {
	return &activity{sessions: map[string]*activeSession{}, presence: map[string]nowPlaying{}}
}

type activityRequest struct {
	ClientName    *string  `json:"clientName"`
	ClientVersion *string  `json:"clientVersion"`
	DeviceID      *string  `json:"deviceId"`
	DeviceName    *string  `json:"deviceName"`
	DeviceType    *string  `json:"deviceType"`
	VideoURL      *string  `json:"videoUrl"`
	Title         *string  `json:"title"`
	Thumbnail     *string  `json:"thumbnail"`
	ChannelName   *string  `json:"channelName"`
	PositionMs    int64    `json:"positionMs"`
	DurationMs    *int64   `json:"durationMs"`
	Paused        bool     `json:"paused"`
	ChannelURL    *string  `json:"channelUrl"`
	IsLive        *bool    `json:"isLive"`
	PlaybackSpeed *float64 `json:"playbackSpeed"`
}

func text(p *string, limit int) *string {
	if p == nil {
		return nil
	}
	t := strings.TrimSpace(*p)
	if t == "" {
		return nil
	}
	if len(t) > limit {
		t = t[:limit]
	}
	return &t
}

func (s *Server) sessionRoutes(rt *Router) {
	handle := func(kind string) http.HandlerFunc {
		return s.authed(func(w http.ResponseWriter, r *http.Request, user string) {
			var req activityRequest
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
			if err != nil || json.Unmarshal(body, &req) != nil {
				plain(w, r, http.StatusBadRequest, "Invalid request body")
				return
			}
			if kind == "start" && (req.VideoURL == nil || req.Title == nil) {
				plain(w, r, http.StatusBadRequest, "Invalid request body")
				return
			}
			if kind == "start" && (strings.TrimSpace(*req.VideoURL) == "" || strings.TrimSpace(*req.Title) == "") {
				plain(w, r, http.StatusBadRequest, "Missing now playing fields")
				return
			}
			st, err := s.Admin.Get(r.Context())
			var keyed bool
			if kind != "activity" {
				s.DB.QueryRow(r.Context(), "SELECT EXISTS (SELECT 1 FROM presence_keys WHERE user_id = $1)", user).Scan(&keyed)
			}
			np := s.activity.report(user, kind, &req, r.UserAgent(), err == nil && st.ActiveSessionsEnabled, keyed)
			if kind == "stop" || kind != "activity" && np != nil {
				s.plugins.Playback(user, req.player(), playbackEvent(kind, np, &req))
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	rt.Handle("POST", "/sessions/activity", handle("activity"))
	rt.Handle("POST", "/sessions/playback/start", handle("start"))
	rt.Handle("POST", "/sessions/playback/progress", handle("progress"))
	rt.Handle("POST", "/sessions/playback/stop", handle("stop"))
}

// player tells one app of a user from another.
func (r *activityRequest) player() string {
	device, client := "", ""
	if r.DeviceID != nil {
		device = *r.DeviceID
	}
	if r.ClientName != nil {
		client = *r.ClientName
	}
	return device + "|" + client
}

// report records the session when the admin turned session tracking on, and the presence only for a user who
// holds a presence key, as ActiveSessionService and PresenceService do separately. It returns what plays now,
// nil once playback stopped.
func (a *activity) report(user, kind string, req *activityRequest, ua string, sessions, presence bool) *nowPlaying {
	now := time.Now().UnixMilli()
	id := user + "|" + req.player()
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, v := range a.sessions {
		if now-v.LastActivityAt > sessionInactivity.Milliseconds() {
			delete(a.sessions, k)
		}
	}
	prev := a.sessions[id]
	var playing *nowPlaying
	rec := &activeSession{ID: id, UserID: user, ClientName: text(req.ClientName, 80), ClientVersion: text(req.ClientVersion, 80),
		DeviceID: text(req.DeviceID, 120), DeviceName: text(req.DeviceName, 120), DeviceType: text(req.DeviceType, 40),
		UserAgent: text(&ua, 300), LastActivityAt: now}
	switch kind {
	case "start", "progress":
		np := nowPlaying{PositionMs: max(0, req.PositionMs), DurationMs: req.DurationMs, Paused: req.Paused, UpdatedAt: now,
			Thumbnail: req.Thumbnail, ChannelName: req.ChannelName}
		if prev != nil && prev.NowPlaying != nil {
			np.VideoURL, np.Title = prev.NowPlaying.VideoURL, prev.NowPlaying.Title
		} else if p, ok := a.presence[user]; ok {
			np.VideoURL, np.Title = p.VideoURL, p.Title
		}
		if req.VideoURL != nil {
			np.VideoURL = *req.VideoURL
		}
		if req.Title != nil {
			np.Title = *req.Title
		}
		if np.VideoURL != "" {
			playing = &np
			rec.NowPlaying = &np
			if presence {
				a.presence[user] = np
			} else {
				delete(a.presence, user)
			}
		}
		rec.LastPlaybackAt = &now
	case "stop":
		rec.LastPlaybackAt = &now
		delete(a.presence, user)
	}
	if sessions {
		a.sessions[id] = rec
	}
	return playing
}

// playbackEvent is a playback report as account plugins receive it: the merged now playing, plus what only the
// report carries.
func playbackEvent(kind string, np *nowPlaying, req *activityRequest) plugins.PlaybackEvent {
	if kind == "stop" || np == nil {
		return plugins.PlaybackEvent{State: plugins.StateStopped}
	}
	ev := plugins.PlaybackEvent{State: plugins.StatePlaying, PositionMs: np.PositionMs}
	if t := text(&np.VideoURL, 2000); t != nil {
		ev.VideoURL = *t
	}
	if t := text(&np.Title, 300); t != nil {
		ev.Title = *t
	}
	if np.Paused {
		ev.State = plugins.StatePaused
	}
	if t := text(np.ChannelName, 200); t != nil {
		ev.ChannelName = *t
	}
	if t := text(np.Thumbnail, 2000); t != nil {
		ev.Thumbnail = plugins.PublicImage(*t)
	}
	if t := text(req.ChannelURL, 2000); t != nil {
		ev.ChannelURL = *t
	}
	if np.DurationMs != nil && *np.DurationMs > 0 {
		ev.DurationMs = *np.DurationMs
	}
	if req.IsLive != nil {
		ev.IsLive = *req.IsLive
	}
	if req.PlaybackSpeed != nil && *req.PlaybackSpeed > 0 && *req.PlaybackSpeed <= 16 {
		ev.Speed = *req.PlaybackSpeed
	}
	return ev
}
