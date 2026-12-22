package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"sync"

	"typetype.dev/server/internal/youtube"
)

// popularSubjects give a new account something to watch. YouTube's own trending page is gone, and what is left of it only
// lists past lives.
var popularSubjects = []string{"science", "music video", "cooking", "gaming", "travel", "technology", "comedy", "nature", "diy", "animation"}

const (
	// popularOfTheWeek searches videos of the last seven days, the most watched first.
	popularOfTheWeek = "CAMSBAgDEAE%3D"
	popularTTL       = 12 * 60 * 60
	popularLongest   = 2 * 3600
)

// trending is what a service puts forward for everyone, kept half an hour.
func (s *Server) trending(ctx context.Context, svc int) ([]youtube.VideoItem, *extractFail) {
	load := s.bilibiliTrending
	switch svc {
	case 0:
		out := s.popular(ctx)
		if len(out) == 0 {
			return nil, noPopular
		}
		return out, nil
	case 6:
		load = s.niconicoTrending
	}
	area := cacheArea[[]youtube.VideoItem]{name: "trending", keepLastGood: true, admit: func(v []youtube.VideoItem) admission {
		return firstPageAdmission("", len(v) == 0, 1800)
	}}
	return publicCached(s, ctx, area, "trending:v1:"+strconv.Itoa(svc), func(ctx context.Context) ([]youtube.VideoItem, *extractFail) {
		out, err := load(ctx)
		if err != nil {
			return nil, noPopular
		}
		return out, nil
	})
}

var noPopular = &extractFail{Status: http.StatusBadGateway, Message: "Could not load popular videos", Code: "error"}

// popular is what was watched most this week on each subject, one subject after the other.
func (s *Server) popular(ctx context.Context) []youtube.VideoItem {
	return s.bySubject(ctx, "popular:v1:", func(ctx context.Context, subject string) ([]youtube.VideoItem, error) {
		page, err := s.YT.Search(ctx, subject, popularOfTheWeek, "")
		return slices.DeleteFunc(page.Items, func(v youtube.VideoItem) bool {
			return v.IsShortFormContent || v.Duration <= 60 || v.Duration > popularLongest
		}), err
	})
}

// popularShorts is the same for Shorts, for those who watch nothing with Shorts beside it yet.
func (s *Server) popularShorts(ctx context.Context) []youtube.VideoItem {
	return s.bySubject(ctx, "popular-shorts:v1:", s.YT.SearchShorts)
}

func (s *Server) bySubject(ctx context.Context, key string, load func(context.Context, string) ([]youtube.VideoItem, error)) []youtube.VideoItem {
	lists := make([][]youtube.VideoItem, len(popularSubjects))
	var wg sync.WaitGroup
	for i, subject := range popularSubjects {
		wg.Go(func() {
			area := cacheArea[[]youtube.VideoItem]{name: "popular", keepLastGood: true, admit: func(v []youtube.VideoItem) admission {
				// The subjects expire one after the other, never all on the same visit.
				return firstPageAdmission("", len(v) == 0, popularTTL+int64(i)*1800)
			}}
			lists[i], _ = publicCached(s, ctx, area, key+subject, func(ctx context.Context) ([]youtube.VideoItem, *extractFail) {
				out, err := load(ctx, subject)
				if err != nil {
					return nil, noPopular
				}
				return out, nil
			})
		})
	}
	wg.Wait()
	return inTurn(lists)
}

func inTurn(lists [][]youtube.VideoItem) []youtube.VideoItem {
	var out []youtube.VideoItem
	seen := map[string]bool{}
	for rank := 0; ; rank++ {
		more := false
		for _, l := range lists {
			if rank >= len(l) {
				continue
			}
			more = true
			if !seen[l[rank].URL] {
				seen[l[rank].URL] = true
				out = append(out, l[rank])
			}
		}
		if !more {
			return out
		}
	}
}
