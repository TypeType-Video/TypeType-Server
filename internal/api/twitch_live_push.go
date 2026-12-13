package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const twitchServiceID = -1

func twitchLivePushEvent(instance, streamID string) string {
	sum := sha256.Sum256([]byte(instance + "|" + twitchLiveType + "|" + streamID))
	return hex.EncodeToString(sum[:])
}

func twitchLivePayload(instance, user, event string, st twitchLiveStream) pushPayload {
	login := strings.ToLower(st.User.Login)
	channel := "https://www.twitch.tv/" + login
	return pushPayload{Version: 1, EventType: twitchLiveType, ServiceID: twitchServiceID, ServiceName: "Twitch", EventID: event,
		VideoID: st.ID, VideoURL: channel, ChannelID: channel, ChannelName: st.User.DisplayName, ChannelAvatarURL: st.User.Avatar,
		InstanceID: instance, AccountID: user, PublishedAt: st.StartedAt.UnixMilli(), Title: st.Title}
}

// pushTwitchLives sends the streams that just started to the user's devices, once per stream and device, through the
// same delivery records as new videos. The notification list already holds them for the devices without push.
func (s *Server) pushTwitchLives(ctx context.Context, user string, started []twitchLiveStream) error {
	if !s.features.pushEnabled || len(started) == 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	devices, err := s.pushDevices(ctx, user, now)
	if err != nil || len(devices) == 0 {
		return err
	}
	instance := s.pushInstanceID()
	var work []pushWork
	err = pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		work = nil
		for _, st := range started {
			event := twitchLivePushEvent(instance, st.ID)
			p := twitchLivePayload(instance, user, event, st)
			if _, err := tx.Exec(ctx, `INSERT INTO push_notification_events (event_id, event_type, instance_id, service_id, channel_id, video_id, video_url, title,
channel_name, channel_avatar_url, published_at, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT DO NOTHING`,
				event, twitchLiveType, instance, twitchServiceID, p.ChannelID, p.VideoID, p.VideoURL, p.Title, p.ChannelName, p.ChannelAvatarURL,
				p.PublishedAt, now); err != nil {
				return err
			}
			payload := encodePushPayload(p)
			for _, d := range devices {
				claimed, err := claimPush(ctx, tx, event, user, d.deviceID, true, now)
				if err != nil {
					return err
				}
				if claimed {
					work = append(work, pushWork{event, d, payload})
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, w := range work {
		s.deliverPush(ctx, user, w)
	}
	return nil
}
