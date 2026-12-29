package api

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"typetype.dev/server/internal/recent"
	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/recommender"
	"typetype.dev/server/internal/store"
)

const (
	picturesMost = 16
	// A Short asked for again was lost or could not be read: it waits an hour.
	picturesAgain   = time.Hour
	picturesKnown   = 20000
	picturesAtOnce  = 2
	framesAtOnce    = 6
	picturesTimeout = 20 * time.Second
	longestFrame    = 256 << 10
)

// shortFrames are three moments of a Short that YouTube keeps as small pictures.
var shortFrames = [...]string{"hq1", "hq2", "hq3"}

// shortsPictures brings the recommender the pictures it asks for: once a Short, whoever watches it, and never what they
// watch.
type shortsPictures struct {
	s     *Server
	sent  *recent.Memory[uint32, time.Time]
	turns chan struct{}
}

func newShortsPictures(s *Server) *shortsPictures {
	return &shortsPictures{s: s, sent: recent.New[uint32, time.Time](picturesKnown), turns: make(chan struct{}, picturesAtOnce)}
}

// bring returns at once. While others are being fetched these are left out: the next page asks again.
func (p *shortsPictures) bring(urls []string, among map[string]recommend.ShortCandidate) {
	var wanted []recommend.ShortCandidate
	for _, u := range urls {
		c, known := among[u]
		if !known || len(wanted) == picturesMost {
			continue
		}
		if at, done := p.sent.Get(c.Key); !done || time.Since(at) > picturesAgain {
			wanted = append(wanted, c)
		}
	}
	if len(wanted) == 0 {
		return
	}
	select {
	case p.turns <- struct{}{}:
	default:
		return
	}
	for _, c := range wanted {
		p.sent.Put(c.Key, time.Now())
	}
	go func() {
		defer func() { <-p.turns }()
		ctx, cancel := context.WithTimeout(context.Background(), picturesTimeout)
		defer cancel()
		if shorts := p.fetch(ctx, wanted); len(shorts) > 0 {
			p.s.rec.shorts.Pictures(ctx, shorts)
		}
	}()
}

func (p *shortsPictures) fetch(ctx context.Context, wanted []recommend.ShortCandidate) []recommender.ShortPictures {
	all := make([]recommender.ShortPictures, len(wanted))
	slots := make(chan struct{}, framesAtOnce)
	var wg sync.WaitGroup
	for i, c := range wanted {
		all[i] = recommender.ShortPictures{Key: c.Key, Frames: make([][]byte, len(shortFrames))}
		for j, frame := range shortFrames {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				all[i].Frames[j] = p.frame(ctx, "https://i.ytimg.com/vi/"+store.VideoID(c.Video.URL)+"/"+frame+".jpg")
			})
		}
	}
	wg.Wait()
	out := all[:0]
	for _, s := range all {
		if s.Whole() {
			out = append(out, s)
		}
	}
	return out
}

func (p *shortsPictures) frame(ctx context.Context, address string) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", browserUA)
	res, err := p.s.proxyClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, longestFrame))
	if err != nil {
		return nil
	}
	return b
}
