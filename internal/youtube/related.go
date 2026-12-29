package youtube

import (
	"context"
	"time"
)

// Suggested is what YouTube puts beside a video: ordinary videos, and the Shorts of the shelf some answers carry.
type Suggested struct {
	Videos []VideoItem `json:"videos"`
	Shorts []VideoItem `json:"shorts"`
}

// Related reads only the watch page's next response, which is all the recommendation pool needs from a seed video.
func (c *Client) Related(ctx context.Context, id string) (*Suggested, error) {
	n, err := c.call(ctx, Web, "next", map[string]any{"videoId": id, "contentCheckOk": true, "racyCheckOk": true}, nextSkip)
	if err != nil {
		return nil, err
	}
	w := &Watch{}
	parseNext(w, n, time.Now())
	return &Suggested{Videos: w.Related, Shorts: w.RelatedShorts}, nil
}
