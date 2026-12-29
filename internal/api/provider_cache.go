package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"typetype.dev/server/internal/bilibili"
	"typetype.dev/server/internal/niconico"
	"typetype.dev/server/internal/youtube"
)

// A pointer resting on a card, the press and the watch page each ask for the same video within seconds: one answer of
// the provider serves them all. It is short, so that opening a video again also renews links that stopped working.
const (
	providerVideoTTL   = 2 * time.Minute
	providerRelatedTTL = 6 * time.Hour
	providerWait       = 25 * time.Second
)

func fromProvider[T any](s *Server, ctx context.Context, key string, ttl time.Duration, load func(context.Context) (T, error)) (T, error) {
	return fromProviderIf(s, ctx, key, func(T) admission { return admission{kind: admitValid, ttl: ttl} }, load)
}

func fromProviderIf[T any](s *Server, ctx context.Context, key string, admit func(T) admission, load func(context.Context) (T, error)) (T, error) {
	area := cacheArea[T]{name: "provider", noBackoff: true, admit: admit}
	v, f := publicCached(s, ctx, area, key, func(ctx context.Context) (T, *extractFail) {
		ctx, cancel := context.WithTimeout(ctx, providerWait)
		defer cancel()
		v, err := load(ctx)
		if err != nil {
			return v, &extractFail{Status: http.StatusBadGateway, Message: err.Error(), bad: true, cause: err}
		}
		return v, nil
	})
	if f != nil {
		return v, f.cause
	}
	return v, nil
}

// bilibiliVideo loads a part of a video as a visitor. What a signed-in account gets is its own and is never shared.
func (s *Server) bilibiliVideo(ctx context.Context, raw string) (*bilibili.Video, error) {
	bv, part := bilibili.BVID(raw), bilibili.Part(raw)
	if bv == "" || part < 1 {
		return s.bili.Video(ctx, raw)
	}
	n := strconv.Itoa(part)
	return fromProvider(s, ctx, "bilibili:video:v1:"+bv+":"+n, providerVideoTTL, func(ctx context.Context) (*bilibili.Video, error) {
		if s.biliGuard.holding(time.Now()) {
			return nil, bilibili.ErrRiskControl
		}
		v, err := s.bili.Video(ctx, "https://www.bilibili.com/video/"+bv+"?p="+n)
		s.biliGuard.answered(err, time.Now())
		return v, err
	})
}

func (s *Server) bilibiliRelated(ctx context.Context, bv string) []youtube.VideoItem {
	if bv == "" || s.biliGuard.holding(time.Now()) {
		return nil
	}
	list, _ := fromProvider(s, ctx, "bilibili:related:v1:"+bv, providerRelatedTTL, func(ctx context.Context) ([]youtube.VideoItem, error) {
		raw, err := s.bili.Related(ctx, bv)
		return itemsOf(raw, func(o map[string]any) (youtube.VideoItem, bool) { return bilibiliItem(o), true }), err
	})
	return list
}

func (s *Server) niconicoVideo(ctx context.Context, id string) (*niconico.Video, error) {
	return fromProvider(s, ctx, "niconico:video:v1:"+id, providerVideoTTL, func(ctx context.Context) (*niconico.Video, error) {
		return s.nico.Watch(ctx, id)
	})
}

func (s *Server) niconicoRelated(ctx context.Context, id string) []youtube.VideoItem {
	list, _ := fromProvider(s, ctx, "niconico:related:v1:"+id, providerRelatedTTL, func(ctx context.Context) ([]youtube.VideoItem, error) {
		raw, err := s.nico.Related(ctx, id)
		return itemsOf(raw, niconicoRelatedItem), err
	})
	return list
}

func itemsOf(raw []map[string]any, item func(map[string]any) (youtube.VideoItem, bool)) []youtube.VideoItem {
	out := make([]youtube.VideoItem, 0, len(raw))
	for _, o := range raw {
		if it, ok := item(o); ok {
			out = append(out, it)
		}
	}
	return out
}
