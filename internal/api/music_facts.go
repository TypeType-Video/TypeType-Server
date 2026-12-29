package api

import (
	"context"
	"time"

	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/youtube"
)

const musicCategory = "Music"

// videoOpened keeps what a freshly opened video says about itself: whether YouTube files it under Music, and its
// facts for the recommender's catalogue. Neither names who opened it.
func (s *Server) videoOpened(ctx context.Context, resp *streamResponse) {
	if resp.Category == "" && len(resp.Tags) == 0 {
		return
	}
	if resp.Category != "" {
		if _, err := s.DB.Exec(ctx, `INSERT INTO youtube_music_facts (video_id, channel_url, music, seen_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (video_id) DO UPDATE SET channel_url = EXCLUDED.channel_url, music = EXCLUDED.music, seen_at = EXCLUDED.seen_at
WHERE youtube_music_facts.music <> EXCLUDED.music OR youtube_music_facts.channel_url <> EXCLUDED.channel_url`,
			resp.ID, channelKey(resp.UploaderURL), resp.Category == musicCategory, time.Now().UnixMilli()); err != nil {
			s.Log.Warn("music fact write", "videoId", resp.ID, "err", err)
		}
	}
	if s.rec != nil {
		s.rec.catalogue.Add(recommender.CatalogueVideo{URL: youtube.WatchURL(resp.ID), Title: resp.Title, UploaderURL: resp.UploaderURL,
			Category: resp.Category, Tags: resp.Tags, Description: resp.Description})
	}
}
