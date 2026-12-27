package recommender

import (
	"context"

	"typetype.dev/server/internal/youtube"
)

// MarkMusic says of each candidate whether it is music, for the recommender to leave it out.
func (s *Sources) MarkMusic(ctx context.Context, c Candidates) {
	if s.load.Music == nil || len(c.VideosByURL) == 0 {
		return
	}
	videos := make([]youtube.VideoItem, 0, len(c.VideosByURL))
	for _, v := range c.VideosByURL {
		videos = append(videos, v)
	}
	music := s.load.Music(ctx, videos)
	if len(music) == 0 {
		return
	}
	for _, g := range c.Groups {
		group, _ := g.(map[string]any)
		list, _ := group["videos"].([]any)
		for _, item := range list {
			if video, ok := item.(map[string]any); ok && music[text(video, "url")] {
				video["music"] = true
			}
		}
	}
}

// markMusic says of each watched video whether it is music: a person who hides music gets a page that starts from
// their other interests.
func (h *History) markMusic(ctx context.Context, watches []HistoryItem) {
	if h.Music == nil || len(watches) == 0 {
		return
	}
	videos := make([]youtube.VideoItem, len(watches))
	for i, w := range watches {
		videos[i] = youtube.VideoItem{URL: w.URL, Title: w.Title, UploaderName: w.ChannelName, UploaderURL: w.ChannelURL}
	}
	music := h.Music(ctx, videos)
	for i := range watches {
		watches[i].Music = music[watches[i].URL]
	}
}

// hidesMusic reads the choice of the person out of the snapshot sent to the recommender.
func hidesMusic(snapshot map[string]any) bool {
	overrides, _ := snapshot["overrides"].(map[string]any)
	hides, _ := overrides["hide_music"].(bool)
	return hides
}
