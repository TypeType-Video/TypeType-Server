package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/plugins"
	"typetype.dev/server/internal/youtube"
)

func (s *Server) pluginRoutes(rt *Router) {
	rt.Handle("GET", "/services", s.services)
	rt.Handle("GET", "/plugins/icons/{serviceId}", s.pluginIcon)
	rt.Handle("GET", "/streams/plugin", s.zones.streams.Limit(nil, s.pluginStream))
	s.pluginMediaRoutes(rt)
	s.pluginAdminRoutes(rt)
	s.accountPluginRoutes(rt)
}

func formatOf(mime string) string {
	switch {
	case strings.Contains(mime, "webm") && strings.HasPrefix(mime, "audio"):
		return "WEBMA"
	case strings.Contains(mime, "webm"):
		return "WEBM"
	case strings.HasPrefix(mime, "audio"):
		return "M4A"
	}
	return "MPEG_4"
}

func (s *Server) pluginStream(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	p := s.plugins.ForURL(raw)
	if p == nil {
		httpx.Error(w, r, http.StatusBadRequest, "URL does not match stream endpoint", "provider_mismatch")
		return
	}
	user, ok := s.publicAccess(w, r)
	if !ok {
		return
	}
	hidden := func(youtube.VideoItem) bool { return false }
	var focus *focusProfile
	if user != "" && !strings.HasPrefix(user, "guest:") {
		if h, err := s.blockedFilter(r, user); err == nil {
			hidden = h
		}
		focus = s.focusFor(r.Context(), user)
	}
	if hidden(youtube.VideoItem{URL: raw}) {
		httpx.Error(w, r, http.StatusForbidden, "Video is blocked", "content_blocked")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	v, perr := p.Video(ctx, raw)
	if perr != nil {
		pluginError(w, r, perr)
		return
	}
	resp := s.pluginStreamResponse(p, raw, v)
	if hidden(youtube.VideoItem{URL: raw, UploaderURL: resp.UploaderURL, UploaderName: resp.UploaderName}) {
		httpx.Error(w, r, http.StatusForbidden, "Channel is blocked", "content_blocked")
		return
	}
	access := s.accessFor(r.Context(), user)
	if !access.allowsUploader(resp.UploaderURL, resp.UploaderName) {
		plain(w, r, http.StatusForbidden, "Channel is not allowed")
		return
	}
	if b := focus.playbackBlock(resp.UploaderURL, resp.PublishedAt); b != nil {
		b["channelUrl"], b["channelName"], b["channelAvatarUrl"], b["videoTitle"] = resp.UploaderURL, resp.UploaderName, resp.UploaderAvatarURL, resp.Title
		b["requestId"] = httpx.RequestID(r.Context())
		httpx.JSON(w, http.StatusForbidden, b)
		return
	}
	kept := resp.RelatedStreams[:0]
	for _, it := range resp.RelatedStreams {
		if !hidden(it) && (focus == nil || focus.keepsFeedVideo(it)) && access.allowsUploader(it.UploaderURL, it.UploaderName) {
			kept = append(kept, it)
		}
	}
	resp.RelatedStreams = kept
	httpx.JSON(w, http.StatusOK, resp)
}

func (s *Server) pluginStreamResponse(p *plugins.Plugin, raw string, v *plugins.Video) streamResponse {
	item := s.pluginItem(p, v.VideoItem)
	tags := v.Tags
	if tags == nil {
		tags = []string{}
	}
	resp := streamResponse{ID: v.URL, Title: v.Title, Description: v.Description, UploaderName: v.UploaderName,
		UploaderURL: v.UploaderURL, UploaderAvatarURL: item.UploaderAvatarURL, ThumbnailURL: item.ThumbnailURL,
		Duration: v.DurationSeconds, ViewCount: v.ViewCount, LikeCount: v.LikeCount, DislikeCount: -1, Uploaded: item.Uploaded,
		UploadDate: item.UploadDate, PublishedAt: item.PublishedAt, UploaderSubscriberCount: -1, Visibility: "public", Tags: tags,
		Category: v.Category, License: v.License, StreamType: item.StreamType, IsLive: v.IsLive, StreamSegments: []youtube.Chapter{},
		VideoStreams: []videoStream{}, AudioStreams: []audioStream{}, VideoOnlyStreams: []videoStream{}, Subtitles: []youtube.Subtitle{},
		PreviewFrames: []youtube.Frames{}, SponsorBlockSegments: []sponsorSegment{}, RelatedStreams: s.pluginItems(p, v.Related),
		Collections: []any{}, Parts: []any{}, EndScreenElements: []youtube.EndScreenItem{}, StartPosition: startParam(raw)}
	if v.DislikeCount > 0 {
		resp.DislikeCount = v.DislikeCount
	}
	resp.HlsURL, resp.DashMpdURL = s.media(p, v.Streams.HLS), s.media(p, v.Streams.DASH)
	for _, f := range v.Streams.Files {
		link := s.media(p, f.URL)
		var codec *string
		if f.Codec != "" {
			c := f.Codec
			codec = &c
		}
		var bitrate *int64
		if f.Bitrate > 0 {
			b := f.Bitrate
			bitrate = &b
		}
		switch f.Kind {
		case plugins.FileAudio:
			resp.AudioStreams = append(resp.AudioStreams, audioStream{URL: link, MimeType: f.MimeType, Format: formatOf(f.MimeType),
				Bitrate: bitrate, Codec: codec, Itag: -1, ContentLength: f.ContentLength, DeliveryMethod: "progressive", IsOriginal: true})
		default:
			vs := videoStream{URL: link, MimeType: f.MimeType, Format: formatOf(f.MimeType), Bitrate: bitrate, Codec: codec,
				IsVideoOnly: f.Kind == plugins.FileVideo, Itag: -1, Width: f.Width, Height: f.Height, Fps: f.Fps,
				ContentLength: f.ContentLength, DeliveryMethod: "progressive"}
			if f.Height > 0 {
				vs.Resolution = strconv.Itoa(f.Height) + "p"
			}
			if vs.IsVideoOnly {
				resp.VideoOnlyStreams = append(resp.VideoOnlyStreams, vs)
			} else {
				resp.VideoStreams = append(resp.VideoStreams, vs)
			}
		}
	}
	for _, sub := range v.Subtitles {
		resp.Subtitles = append(resp.Subtitles, youtube.Subtitle{URL: s.media(p, sub.URL), MimeType: sub.MimeType,
			LanguageTag: sub.Language, DisplayLanguageName: sub.Name, IsAutoGenerated: sub.AutoGenerated})
	}
	return resp
}
