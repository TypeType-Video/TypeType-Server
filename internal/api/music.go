package api

import (
	"context"
	"net/http"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

const (
	// A channel speaks for its videos once YouTube filed this many of them, and four in five the same way.
	musicChannelKnown = 2
	musicChannelShare = 0.8
)

const musicQuery = `WITH asked AS (SELECT * FROM unnest($1::text[], $2::text[], $3::text[]) AS a (url, id, channel)),
channels AS (SELECT channel_url, count(*) AS known, count(*) FILTER (WHERE music) AS music FROM youtube_music_facts
WHERE channel_url = ANY($3) AND channel_url <> '' GROUP BY channel_url)
SELECT a.url, f.music, COALESCE(c.known, 0), COALESCE(c.music, 0) FROM asked a
LEFT JOIN youtube_music_facts f ON f.video_id = a.id LEFT JOIN channels c ON c.channel_url = a.channel
WHERE f.video_id IS NOT NULL OR c.channel_url IS NOT NULL`

// musicAmong tells which of these videos are music. A title written as music is music even when YouTube filed the
// video elsewhere, which it does for about one in six. Otherwise what YouTube said of the video when someone opened it
// comes first, then what it said of the other videos of its channel, then the artist badge of the channel, the weakest
// since artists also post what is not music.
func (s *Server) musicAmong(ctx context.Context, videos []youtube.VideoItem) (map[string]bool, error) {
	out := map[string]bool{}
	if len(videos) == 0 {
		return out, nil
	}
	urls, ids, channels := make([]string, len(videos)), make([]string, len(videos)), make([]string, len(videos))
	for i, v := range videos {
		urls[i], ids[i], channels[i] = v.URL, store.VideoID(v.URL), channelKey(v.UploaderURL)
		if v.UploaderArtist {
			out[v.URL] = true
		}
	}
	rows, err := s.DB.Query(ctx, musicQuery, urls, ids, channels)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var url string
		var fact *bool
		var known, music int
		if err := rows.Scan(&url, &fact, &known, &music); err != nil {
			return nil, err
		}
		switch {
		case fact != nil:
			out[url] = *fact
		case known >= musicChannelKnown && float64(music) >= musicChannelShare*float64(known):
			out[url] = true
		case known >= musicChannelKnown && float64(known-music) >= musicChannelShare*float64(known):
			out[url] = false
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, v := range videos {
		if titledAsMusic(v) {
			out[v.URL] = true
		} else if !out[v.URL] {
			delete(out, v.URL)
		}
	}
	return out, nil
}

func (s *Server) hidesMusic(r *http.Request, user string) bool {
	st, err := s.settings(r, user)
	return err == nil && st.HideMusicOnHome
}

// withoutMusic leaves the music out of what the built-in home draws from, so its pages stay as full.
func (s *Server) withoutMusic(ctx context.Context, pool recommend.Pool) (recommend.Pool, error) {
	music, err := s.musicAmong(ctx, append(append([]youtube.VideoItem{}, pool.Subscriptions...), pool.Discovery...))
	if err != nil || len(music) == 0 {
		return pool, err
	}
	keep := func(videos []recommend.Video) []recommend.Video {
		kept := make([]recommend.Video, 0, len(videos))
		for _, v := range videos {
			if !music[v.URL] {
				kept = append(kept, v)
			}
		}
		return kept
	}
	pool.Subscriptions, pool.Discovery = keep(pool.Subscriptions), keep(pool.Discovery)
	return pool, nil
}
