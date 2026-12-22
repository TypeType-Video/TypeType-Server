package api

import (
	"context"
	"strconv"
	"strings"

	"typetype.dev/server/internal/bilibili"
	"typetype.dev/server/internal/niconico"
	"typetype.dev/server/internal/youtube"
)

const listPagePrefix = "list1."

// publicPlaylist shares a page of a playlist for ten minutes: the watch page asks for it again at every video of it.
func (s *Server) publicPlaylist(ctx context.Context, raw, next string) (youtube.PublicPlaylist, error) {
	admit := func(p youtube.PublicPlaylist) admission { return firstPageAdmission(next, len(p.Videos) == 0, 600) }
	return fromProviderIf(s, ctx, publicCacheKey("playlist", raw, next), admit, func(ctx context.Context) (youtube.PublicPlaylist, error) {
		return s.loadPlaylist(ctx, raw, next)
	})
}

func (s *Server) loadPlaylist(ctx context.Context, raw, next string) (youtube.PublicPlaylist, error) {
	if ref, ok := bilibili.ParseList(raw); ok {
		return s.bilibiliPlaylist(ctx, ref, next)
	}
	if ref, ok := niconico.ParseList(raw); ok {
		return s.niconicoPlaylist(ctx, ref, next)
	}
	return s.YT.Playlist(ctx, raw, next)
}

func listPage(next string) (int, error) {
	if next == "" {
		return 1, nil
	}
	page, err := strconv.Atoi(strings.TrimPrefix(next, listPagePrefix))
	if err != nil || !strings.HasPrefix(next, listPagePrefix) || page < 2 || page > 10000 {
		return 0, youtube.ErrBadPage
	}
	return page, nil
}

func nextListPage(page int, more bool) *string {
	if !more {
		return nil
	}
	next := listPagePrefix + strconv.Itoa(page+1)
	return &next
}

func (s *Server) bilibiliPlaylist(ctx context.Context, ref bilibili.ListRef, next string) (youtube.PublicPlaylist, error) {
	page, err := listPage(next)
	if err != nil {
		return youtube.PublicPlaylist{}, err
	}
	l, err := s.bili.List(ctx, ref, page)
	if err != nil {
		return youtube.PublicPlaylist{}, err
	}
	if l.Mid > 0 {
		ref.Mid = strconv.FormatInt(l.Mid, 10)
	}
	card, _ := s.bili.Card(ctx, ref.Mid)
	owner, _ := card["card"].(map[string]any)
	name, _ := owner["name"].(string)
	face, _ := owner["face"].(string)
	kind := "collection"
	if ref.Series {
		kind = "series"
	}
	out := youtube.PublicPlaylist{Videos: []youtube.VideoItem{}, NextPage: nextListPage(page, l.More),
		Playlist: youtube.PlaylistResult{ID: ref.URL(), URL: ref.URL(), Title: l.Title, ThumbnailURL: https(l.Cover), UploaderName: name,
			StreamCount: l.Total, PlaylistType: kind}}
	for _, o := range l.Items {
		it := biliSpaceVideo(o, name, https(face))
		if it.UploaderURL == "" && l.Mid > 0 {
			it.UploaderURL = spaceURL(l.Mid)
		}
		out.Videos = append(out.Videos, it)
	}
	coverFromFirstVideo(&out)
	return out, nil
}

func (s *Server) niconicoPlaylist(ctx context.Context, ref niconico.ListRef, next string) (youtube.PublicPlaylist, error) {
	page, err := listPage(next)
	if err != nil {
		return youtube.PublicPlaylist{}, err
	}
	l, err := s.nico.List(ctx, ref, page)
	if err != nil {
		return youtube.PublicPlaylist{}, err
	}
	out := youtube.PublicPlaylist{Videos: []youtube.VideoItem{}, NextPage: nextListPage(page, l.More),
		Playlist: youtube.PlaylistResult{ID: ref.URL(), URL: ref.URL(), Title: l.Title, ThumbnailURL: l.Cover, UploaderName: l.Owner,
			StreamCount: l.Total, PlaylistType: "normal"}}
	for _, o := range l.Items {
		if it, ok := niconicoRelatedItem(map[string]any{"content": o}); ok {
			out.Videos = append(out.Videos, it)
		}
	}
	coverFromFirstVideo(&out)
	return out, nil
}

func coverFromFirstVideo(p *youtube.PublicPlaylist) {
	if p.Playlist.ThumbnailURL == "" && len(p.Videos) > 0 {
		p.Playlist.ThumbnailURL = p.Videos[0].ThumbnailURL
	}
}
