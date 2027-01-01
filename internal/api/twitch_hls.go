package api

import (
	"context"
	"errors"
	"io"
	"net/http"
)

// hls reads a playlist or a segment from the live service, whose links carry their own signature.
func (t *twitch) hls(ctx context.Context, file string, limit int64) ([]byte, error) {
	res, err := t.openHLS(ctx, file, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("live service: " + res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("live service: too large")
	}
	return b, err
}

func (t *twitch) openHLS(ctx context.Context, file string, from *http.Request) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", t.base+"/hls/"+file, nil)
	if err != nil {
		return nil, err
	}
	if from != nil {
		for _, name := range []string{"User-Agent", "Range"} {
			if value := from.Header.Get(name); value != "" {
				req.Header.Set(name, value)
			}
		}
	}
	return t.streams.Do(req)
}
