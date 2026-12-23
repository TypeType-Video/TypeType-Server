package recommender

import (
	"cmp"
	"context"

	"typetype.dev/server/internal/store"
	"typetype.dev/server/internal/youtube"
)

// KnownVideos is RecommenderKnownVideos.find: the videos a "videos" source names, as the user's history keeps them,
// in the order asked; a URL never watched is left out. The viewings of a video complete each other, the newest first,
// so one saved without its title does not hide the title of another.
func KnownVideos(ctx context.Context, db Querier, user string, urls []string) ([]youtube.VideoItem, error) {
	if len(urls) == 0 {
		return nil, nil
	}
	found := map[string]youtube.VideoItem{}
	for from := 0; from < len(urls); from += 1000 {
		rows, err := db.Query(ctx, `SELECT url, title, thumbnail, channel_name, channel_url, channel_avatar, duration, view_count, published_at FROM history
WHERE user_id = $1 AND url = ANY($2) ORDER BY watched_at DESC, id DESC`, user, urls[from:min(from+1000, len(urls))])
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var v youtube.VideoItem
			var published int64
			if err := rows.Scan(&v.URL, &v.Title, &v.ThumbnailURL, &v.UploaderName, &v.UploaderURL, &v.UploaderAvatarURL, &v.Duration,
				&v.ViewCount, &published); err != nil {
				rows.Close()
				return nil, err
			}
			v.ID = cmp.Or(store.VideoID(v.URL), v.URL)
			v.Uploaded = -1
			if published > 0 {
				v.Uploaded, v.PublishedAt = published, &published
			}
			if v.ViewCount <= 0 {
				v.ViewCount = -1
			}
			v.StreamType = "video_stream"
			v.IsShortFormContent = isShortsURL(v.URL)
			if newer, ok := found[v.URL]; ok {
				v = completed(newer, v)
			}
			found[v.URL] = v
		}
		rows.Close()
	}
	var out []youtube.VideoItem
	for _, u := range urls {
		if v, ok := found[u]; ok {
			out = append(out, v)
		}
	}
	return out, nil
}

func completed(v, older youtube.VideoItem) youtube.VideoItem {
	if v.Title == "" || v.Title == store.FallbackTitle("", v.URL) {
		v.Title = older.Title
	}
	v.ThumbnailURL = cmp.Or(v.ThumbnailURL, older.ThumbnailURL)
	v.UploaderName = cmp.Or(v.UploaderName, older.UploaderName)
	v.UploaderURL = cmp.Or(v.UploaderURL, older.UploaderURL)
	v.UploaderAvatarURL = cmp.Or(v.UploaderAvatarURL, older.UploaderAvatarURL)
	v.Duration = cmp.Or(v.Duration, older.Duration)
	if v.ViewCount < 0 {
		v.ViewCount = older.ViewCount
	}
	if v.PublishedAt == nil {
		v.Uploaded, v.PublishedAt = older.Uploaded, older.PublishedAt
	}
	return v
}
