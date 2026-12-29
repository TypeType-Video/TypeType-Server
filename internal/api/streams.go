package api

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/sabr"
	"typetype.dev/server/internal/youtube"
)

type videoStream struct {
	URL            string  `json:"url"`
	MimeType       string  `json:"mimeType"`
	Format         string  `json:"format"`
	Resolution     string  `json:"resolution"`
	Bitrate        *int64  `json:"bitrate"`
	Codec          *string `json:"codec"`
	IsVideoOnly    bool    `json:"isVideoOnly"`
	Itag           int     `json:"itag"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	Fps            int     `json:"fps"`
	ContentLength  int64   `json:"contentLength"`
	InitStart      int64   `json:"initStart"`
	InitEnd        int64   `json:"initEnd"`
	IndexStart     int64   `json:"indexStart"`
	IndexEnd       int64   `json:"indexEnd"`
	DeliveryMethod string  `json:"deliveryMethod"`
	ManifestURL    *string `json:"manifestUrl"`
	SabrSessionURL *string `json:"sabrSessionUrl"`
}

type audioStream struct {
	URL            string  `json:"url"`
	MimeType       string  `json:"mimeType"`
	Format         string  `json:"format"`
	Bitrate        *int64  `json:"bitrate"`
	Codec          *string `json:"codec"`
	Quality        *string `json:"quality"`
	Itag           int     `json:"itag"`
	ContentLength  int64   `json:"contentLength"`
	InitStart      int64   `json:"initStart"`
	InitEnd        int64   `json:"initEnd"`
	IndexStart     int64   `json:"indexStart"`
	IndexEnd       int64   `json:"indexEnd"`
	AudioTrackID   *string `json:"audioTrackId"`
	AudioTrackName *string `json:"audioTrackName"`
	AudioLocale    *string `json:"audioLocale"`
	IsOriginal     bool    `json:"isOriginal"`
	DeliveryMethod string  `json:"deliveryMethod"`
	ManifestURL    *string `json:"manifestUrl"`
	SabrSessionURL *string `json:"sabrSessionUrl"`
}

type streamResponse struct {
	ID                           string              `json:"id"`
	Title                        string              `json:"title"`
	UploaderName                 string              `json:"uploaderName"`
	UploaderURL                  string              `json:"uploaderUrl"`
	UploaderAvatarURL            string              `json:"uploaderAvatarUrl"`
	ThumbnailURL                 string              `json:"thumbnailUrl"`
	Description                  string              `json:"description"`
	Duration                     int64               `json:"duration"`
	ViewCount                    int64               `json:"viewCount"`
	LikeCount                    int64               `json:"likeCount"`
	DislikeCount                 int64               `json:"dislikeCount"`
	UploadDate                   string              `json:"uploadDate"`
	Uploaded                     int64               `json:"uploaded"`
	UploaderSubscriberCount      int64               `json:"uploaderSubscriberCount"`
	UploaderVerified             bool                `json:"uploaderVerified"`
	Category                     string              `json:"category"`
	License                      string              `json:"license"`
	Visibility                   string              `json:"visibility"`
	Tags                         []string            `json:"tags"`
	StreamType                   string              `json:"streamType"`
	IsShortFormContent           bool                `json:"isShortFormContent"`
	RequiresMembership           bool                `json:"requiresMembership"`
	StartPosition                int64               `json:"startPosition"`
	StreamSegments               []youtube.Chapter   `json:"streamSegments"`
	HlsURL                       string              `json:"hlsUrl"`
	DashMpdURL                   string              `json:"dashMpdUrl"`
	VideoStreams                 []videoStream       `json:"videoStreams"`
	AudioStreams                 []audioStream       `json:"audioStreams"`
	OriginalAudioTrackID         *string             `json:"originalAudioTrackId"`
	PreferredDefaultAudioTrackID *string             `json:"preferredDefaultAudioTrackId"`
	VideoOnlyStreams             []videoStream       `json:"videoOnlyStreams"`
	Subtitles                    []youtube.Subtitle  `json:"subtitles"`
	PreviewFrames                []youtube.Frames    `json:"previewFrames"`
	SponsorBlockSegments         []sponsorSegment    `json:"sponsorBlockSegments"`
	SponsorBlockAvailable        bool                `json:"sponsorBlockAvailable"`
	RelatedStreams               []youtube.VideoItem `json:"relatedStreams"`
	PublishedAt                  *int64              `json:"publishedAt"`
	IsLive                       bool                `json:"isLive"`
	IsPostLive                   bool                `json:"isPostLive"`
	restriction                  *youtube.Restriction
	tokenDown                    bool
	IsLiveContent                bool                    `json:"isLiveContent"`
	HasLiveManifest              bool                    `json:"hasLiveManifest"`
	Collections                  []any                   `json:"collections"`
	Parts                        []any                   `json:"parts"`
	EndScreenElements            []youtube.EndScreenItem `json:"endScreenElements"`
}

var youtubeIDRe = regexp.MustCompile(`(?:[?&]v=|youtu\.be/|/shorts/|/embed/|/live/|/v/)([A-Za-z0-9_-]{11})`)

// YouTubeID reads the video id from any YouTube video URL.
func YouTubeID(raw string) string {
	if m := youtubeIDRe.FindStringSubmatch(raw); m != nil {
		return m[1]
	}
	return ""
}

func startParam(raw string) int64 {
	u, err := url.Parse(raw)
	if err != nil {
		return 0
	}
	t := u.Query().Get("t")
	if t == "" {
		t = u.Query().Get("start")
	}
	var total int64
	cur := int64(0)
	for _, c := range strings.TrimSuffix(t, "s") {
		switch {
		case c >= '0' && c <= '9':
			cur = cur*10 + int64(c-'0')
		case c == 'h':
			total, cur = total+cur*3600, 0
		case c == 'm':
			total, cur = total+cur*60, 0
		default:
			return 0
		}
	}
	return total + cur
}

func (s *Server) streamRoutes(rt *Router) {
	rt.Handle("GET", "/streams/youtube/sabr", func(w http.ResponseWriter, r *http.Request) { s.youtubeStream(w, r, false) })
	rt.Handle("GET", "/streams/youtube/live", func(w http.ResponseWriter, r *http.Request) { s.youtubeStream(w, r, true) })
	rt.Handle("GET", "/streams/youtube/sabr/bootstrap", s.youtubeBootstrap)
	rt.Handle("GET", "/streams/audio-only", s.audioOnly)
	rt.Handle("GET", "/streams/audio-only/source", s.audioSource)
	rt.Handle("GET", "/streams/audio-only/hls", s.audioHLS)
	rt.Handle("HEAD", "/streams/audio-only/source", s.audioSource)
	s.sabrManifestRoutes(rt)
	s.sabrSessionRoutes(rt)
	s.dashManifestRoutes(rt)
	s.liveChatRoutes(rt)
}

// youtubeBootstrap answers from the token session alone, like SabrBootstrapStreamService: what the player needs
// to start, without waiting for the related videos.
func (s *Server) youtubeBootstrap(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	if raw == "" {
		plain(w, r, http.StatusBadRequest, "Missing 'url' parameter")
		return
	}
	id := YouTubeID(raw)
	if id == "" {
		httpx.Error(w, r, http.StatusBadRequest, "URL does not match stream endpoint", "provider_mismatch")
		return
	}
	if s.acceptance.waits(id) && s.writeTrouble(w, r, id) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), sabrInfoTimeout)
	defer cancel()
	began := time.Now()
	in, err := s.Sabr.Token().Info(ctx, id)
	s.sabrTrace(r, "stream_bootstrap", nil, "videoId", id, "infoMs", time.Since(began).Milliseconds(), "ok", err == nil)
	if needsSignedIn(id, err) {
		if user := s.optionalUserID(r); s.hasYoutubeSession(ctx, user) {
			in, _, err = s.signedInSabr(ctx, user, id)
		}
	}
	if err != nil {
		s.Log.Warn("bootstrap", "videoId", id, "err", err)
		if s.writeRefusal(w, r, id, err) {
			return
		}
		httpx.Error(w, r, http.StatusBadGateway, "SABR bootstrap metadata unavailable", "error")
		return
	}
	s.earlySession(r, id, in)
	resp := buildStream(id, raw, nil, in)
	m := in.Meta
	resp.UploaderName, resp.UploaderAvatarURL, resp.Description = m.Author, m.ChannelAvatar, m.Description
	if m.ChannelID != "" {
		resp.UploaderURL = youtube.ChannelURL(m.ChannelID)
	}
	resp.ThumbnailURL, resp.ViewCount = m.ThumbnailURL, m.ViewCount
	if m.Tags != nil {
		resp.Tags = m.Tags
	}
	resp.IsLiveContent = m.IsLiveContent || resp.IsLive
	resp.SponsorBlockAvailable = false
	if resp.IsLive && wantsLiveSabr(r) {
		s.addLiveSabr(r.Context(), id, &resp)
	}
	if resp.IsLive && resp.HlsURL != "" {
		resp.HlsURL = s.hlsPath(resp.HlsURL)
	}
	httpx.JSON(w, http.StatusOK, resp)
}

func codec(mime string) *string {
	_, after, ok := strings.Cut(mime, "codecs=")
	if !ok {
		return nil
	}
	c := strings.Trim(strings.TrimSpace(strings.SplitN(after, ";", 2)[0]), `"`)
	if c == "" {
		return nil
	}
	return &c
}

func formatName(container string) string {
	switch strings.ToLower(container) {
	case "video/webm":
		return "WEBM"
	case "video/mp4":
		return "MPEG_4"
	}
	_, sub, _ := strings.Cut(container, "/")
	return strings.ToUpper(sub)
}

func sabrStreams(id string, in *sabr.Info) ([]videoStream, []audioStream) {
	manifest := "/sabr/manifest/" + id
	vs, as := []videoStream{}, []audioStream{}
	for i := range in.Formats {
		f := &in.Formats[i]
		container := containerMime(f.MimeType)
		switch {
		case f.IsVideo() && in.SelectVideo(f.Itag) != nil:
			res := f.QualityLabel
			if res == "" && f.Height > 0 {
				res = strconv.Itoa(f.Height) + "p"
			}
			v := videoStream{MimeType: container, Format: formatName(container), Resolution: res, Codec: codec(f.MimeType),
				IsVideoOnly: true, Itag: f.Itag, Width: max(f.Width, 0), Height: max(f.Height, 0), DeliveryMethod: "sabr",
				ContentLength: f.Size.Int(),
				ManifestURL:   strp(manifest), SabrSessionURL: strp("/sabr/session/" + id + "?videoItag=" + strconv.Itoa(f.Itag))}
			if f.Bitrate > 0 {
				b := f.Bitrate
				v.Bitrate = &b
			}
			vs = append(vs, v)
		case f.IsAudio():
			track := ""
			if t := f.AudioTrackID(); t != nil {
				track = *t
			}
			if in.SelectAudio(f.Itag, track) == nil {
				continue
			}
			_, sub, _ := strings.Cut(container, "/")
			a := audioStream{MimeType: container, Format: strings.ToUpper(sub), Codec: codec(f.MimeType), Itag: f.Itag,
				AudioTrackID: f.AudioTrackID(), IsOriginal: f.IsOriginal(), DeliveryMethod: "sabr", ManifestURL: strp(manifest),
				ContentLength: f.Size.Int()}
			session := "/sabr/session/" + id + "?audioItag=" + strconv.Itoa(f.Itag)
			if track != "" {
				session += "&audioTrackId=" + url.QueryEscape(track)
				locale, _, _ := strings.Cut(track, ".")
				a.AudioLocale = &locale
			}
			if f.AudioTrack != nil && f.AudioTrack.DisplayName != "" {
				a.AudioTrackName = strp(f.AudioTrack.DisplayName)
			}
			a.SabrSessionURL = &session
			if f.Bitrate/1000 > 0 {
				b := f.Bitrate / 1000
				a.Bitrate = &b
			}
			if f.AudioQuality != "" {
				a.Quality = strp(f.AudioQuality)
			}
			as = append(as, a)
		}
	}
	return vs, as
}

func (s *Server) youtubeStream(w http.ResponseWriter, r *http.Request, live bool) {
	{
		raw := r.URL.Query().Get("url")
		if raw == "" {
			plain(w, r, http.StatusBadRequest, "Missing 'url' parameter")
			return
		}
		id := YouTubeID(raw)
		if id == "" {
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
		ryd := s.youtubeDislikes(r.Context(), id)
		core, f := s.youtubeStreamCore(r.Context(), id, raw)
		if f != nil {
			if s.writeTrouble(w, r, id) {
				return
			}
			httpx.Error(w, r, f.Status, f.Message, f.Code)
			return
		}
		resp := *core
		resp.DislikeCount = ryd()
		if segs, _, ok := s.sponsor.renewed.get(id); ok {
			resp.SponsorBlockSegments, resp.SponsorBlockAvailable = segs, true
		}
		applyAudioContract(&resp)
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
		if resp.RelatedStreams != nil {
			related, listHidden := []youtube.VideoItem{}, s.withoutAILabeled(r, user, hidden)
			never, err := s.neverAgain(r.Context(), user, resp.RelatedStreams)
			if err != nil {
				s.Log.Warn("related videos already watched", "err", err)
			}
			for _, v := range access.filter(focus.filter(resp.RelatedStreams)) {
				if _, gone := never[v.URL]; gone {
					continue
				}
				if !listHidden(v) {
					related = append(related, v)
				}
			}
			resp.RelatedStreams = related
		}
		if live {
			if !resp.IsLive || resp.HlsURL == "" {
				httpx.Error(w, r, http.StatusBadGateway, "No active YouTube live stream is available", "live_stream_unavailable")
				return
			}
			resp.VideoStreams, resp.VideoOnlyStreams, resp.AudioStreams, resp.DashMpdURL = []videoStream{}, []videoStream{}, []audioStream{}, ""
		}
		if resp.IsLive && wantsLiveSabr(r) {
			s.addLiveSabr(r.Context(), id, &resp)
		}
		if resp.IsLive && resp.HlsURL != "" {
			resp.HlsURL = s.hlsPath(resp.HlsURL)
		}
		// The server's own lookups want the title and the channel, which a video it cannot play still has.
		described := internalLookup(r.Context()) && resp.Title != ""
		if !described && len(resp.VideoOnlyStreams) == 0 && len(resp.AudioStreams) == 0 && len(resp.VideoStreams) == 0 && resp.HlsURL == "" {
			if rs := resp.restriction; rs != nil && (rs.Code == "age_restricted" || rs.Code == "members_only") {
				requiresSession.Put(id, true)
				if s.hasYoutubeSession(r.Context(), user) {
					s.writeAccountStream(w, r, user, id, raw, &resp)
					return
				}
			}
			if s.acceptance.trouble() == youtubeOK && s.exitRefuses(r.Context(), id, resp.restriction) {
				s.acceptance.exitRefused(id, resp.restriction)
			}
			if resp.restriction != nil && fromExit(resp.restriction) && s.writeTrouble(w, r, id) {
				return
			}
			if resp.restriction != nil {
				s.writeBlocked(w, r, id, resp.restriction)
				return
			}
			if s.writeTrouble(w, r, id) {
				return
			}
			w.Header().Set("Retry-After", "15")
			if resp.tokenDown {
				httpx.Error(w, r, http.StatusServiceUnavailable, "The token service could not get a YouTube token", "token_service_unavailable")
			} else {
				httpx.Error(w, r, http.StatusServiceUnavailable, "No compatible stream is available for this video", "no_playable_streams")
			}
			return
		}
		httpx.JSON(w, http.StatusOK, resp)
	}
}

// fillFromToken takes from the token's own answer what a refused or restricted watch page left out.
func fillFromToken(resp *streamResponse, in *sabr.Info) {
	m := in.Meta
	if resp.UploaderName == "" {
		resp.UploaderName = m.Author
	}
	if resp.UploaderURL == "" && m.ChannelID != "" {
		resp.UploaderURL = youtube.ChannelURL(m.ChannelID)
	}
	if resp.UploaderAvatarURL == "" {
		resp.UploaderAvatarURL = m.ChannelAvatar
	}
	if resp.Category == "" {
		resp.Category = m.Category
	}
	if resp.ThumbnailURL == "" {
		resp.ThumbnailURL = m.ThumbnailURL
	}
	if resp.ViewCount <= 0 && m.ViewCount > 0 {
		resp.ViewCount = m.ViewCount
	}
	if strings.TrimSpace(resp.Description) == "" {
		resp.Description = m.Description
	}
	if len(resp.Tags) == 0 && m.Tags != nil {
		resp.Tags = m.Tags
	}
	if len(resp.Subtitles) == 0 {
		resp.Subtitles = tokenSubtitles(in.Captions)
	}
	if len(resp.PreviewFrames) == 0 {
		resp.PreviewFrames = tokenFrames(in.Storyboards)
	}
}

func tokenSubtitles(captions []sabr.Caption) []youtube.Subtitle {
	out := []youtube.Subtitle{}
	for _, c := range captions {
		if sub, ok := youtube.NewSubtitle(c.URL, c.Language, c.VssID); ok {
			out = append(out, sub)
		}
	}
	return out
}

func tokenFrames(boards []sabr.Storyboard) []youtube.Frames {
	out := []youtube.Frames{}
	for _, b := range boards {
		if b.URL == "" || b.IntervalMs <= 0 {
			continue
		}
		out = append(out, youtube.NewFrames(b.URL, youtube.Frames{FrameWidth: b.Width, FrameHeight: b.Height, TotalCount: b.Count,
			DurationPerFrame: b.IntervalMs, FramesPerPageX: b.Columns, FramesPerPageY: b.Rows}))
	}
	return out
}

func buildStream(id, raw string, wt *youtube.Watch, in *sabr.Info) streamResponse {
	resp := streamResponse{ID: id, ViewCount: -1, LikeCount: -1, DislikeCount: -1, Uploaded: -1, UploaderSubscriberCount: -1,
		Visibility: "public", Tags: []string{}, StreamType: "video_stream", StreamSegments: []youtube.Chapter{},
		VideoStreams: []videoStream{}, AudioStreams: []audioStream{}, VideoOnlyStreams: []videoStream{}, Subtitles: []youtube.Subtitle{},
		PreviewFrames: []youtube.Frames{}, SponsorBlockSegments: []sponsorSegment{}, RelatedStreams: []youtube.VideoItem{},
		Collections: []any{}, Parts: []any{}, EndScreenElements: []youtube.EndScreenItem{}, StartPosition: startParam(raw)}
	if wt != nil {
		resp.Title, resp.Description, resp.UploaderName, resp.UploaderURL = wt.Title, wt.Description, wt.UploaderName, wt.UploaderURL
		resp.UploaderAvatarURL, resp.ThumbnailURL, resp.Duration = wt.UploaderAvatarURL, wt.ThumbnailURL, wt.Duration
		resp.ViewCount, resp.LikeCount, resp.UploadDate, resp.Uploaded = wt.ViewCount, wt.LikeCount, wt.UploadDate, wt.Uploaded
		resp.UploaderSubscriberCount, resp.UploaderVerified, resp.Category, resp.License = wt.Subscribers, wt.Verified, wt.Category, wt.License
		if wt.Unlisted {
			resp.Visibility = "unlisted"
		}
		if wt.Tags != nil {
			resp.Tags = wt.Tags
		}
		if wt.Chapters != nil {
			resp.StreamSegments = wt.Chapters
		}
		resp.Subtitles, resp.PreviewFrames = wt.Subtitles, wt.Frames
		resp.IsLiveContent = wt.LiveContent
		if wt.EndScreen != nil {
			resp.EndScreenElements = wt.EndScreen
		}
	}
	if youtubeSaysLive(wt != nil && wt.Title != "", wt != nil && wt.Live, in) {
		resp.StreamType, resp.IsLive, resp.IsLiveContent = "live_stream", true, true
	}
	if in != nil {
		if resp.Title == "" {
			resp.Title = in.Title
		}
		if resp.Duration == 0 {
			resp.Duration = in.DurationMs / 1000
		}
		fillFromToken(&resp, in)
		if !resp.IsLive {
			resp.VideoOnlyStreams, resp.AudioStreams = sabrStreams(id, in)
			resp.IsPostLive = in.PostLive
		} else if in.HlsURL != "" {
			resp.HlsURL, resp.HasLiveManifest = in.HlsURL, true
		}
	}
	if resp.Uploaded > 0 {
		v := resp.Uploaded
		resp.PublishedAt = &v
	}
	applyAudioContract(&resp)
	return resp
}
