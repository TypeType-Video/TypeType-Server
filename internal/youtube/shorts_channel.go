package youtube

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	channelsFeed = "https://www.youtube.com/feeds/videos.xml?playlist_id=UUSH"
	longestFeed  = 1 << 20
)

var errNoChannelID = errors.New("not the address of a channel by its ID")

type shortsFeed struct {
	Entries []struct {
		ID        string    `xml:"videoId"`
		Title     string    `xml:"title"`
		Channel   string    `xml:"author>name"`
		Published time.Time `xml:"published"`
		Group     struct {
			Thumbnail struct {
				URL string `xml:"url,attr"`
			} `xml:"thumbnail"`
			Statistics struct {
				Views int64 `xml:"views,attr"`
			} `xml:"community>statistics"`
		} `xml:"group"`
	} `xml:"entry"`
}

// NewestShorts are the last fifteen Shorts of a channel, from the public feed of the list YouTube keeps of them: one
// light request, and the only one that tells when each Short came out.
func (c *Client) NewestShorts(ctx context.Context, channel string) ([]VideoItem, error) {
	id, ok := strings.CutPrefix(channel, ChannelURL("UC"))
	if !ok || id == "" {
		return nil, errNoChannelID
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, channelsFeed+id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", Web.UA)
	res, err := c.http.Do(req)
	if err != nil {
		c.noteAnswer(err)
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, nil // Never made a Short.
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("YouTube channel feed: %d ", res.StatusCode)
	}
	var feed shortsFeed
	if err := xml.NewDecoder(io.LimitReader(res.Body, longestFeed)).Decode(&feed); err != nil {
		return nil, err
	}
	out := make([]VideoItem, 0, len(feed.Entries))
	for _, e := range feed.Entries {
		if e.ID == "" || e.Title == "" {
			continue
		}
		out = append(out, VideoItem{ID: WatchURL(e.ID), URL: WatchURL(e.ID), Title: e.Title, ThumbnailURL: e.Group.Thumbnail.URL, UploaderName: e.Channel,
			UploaderURL: channel, Duration: -1, ViewCount: e.Group.Statistics.Views, Uploaded: e.Published.UnixMilli(), StreamType: "video_stream",
			IsShortFormContent: true})
	}
	return out, nil
}
