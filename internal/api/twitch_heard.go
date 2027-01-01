package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"typetype.dev/server/internal/httpx"
)

const (
	// vodHeard is who the links of a heard VOD are signed for, a name no plugin can have.
	vodHeard      = "twitch/heard"
	twitchHLS     = "/live/hls/"
	vodPieceParam = "piece="
	maxVodSegment = 48 << 20
)

// through points the playlists of a VOD at the server when user has a plugin that hears it.
func (v *vodSounds) through(user, video string, res liveResponse) liveResponse {
	if v == nil || res.status != http.StatusOK || !v.ears.Hears() || !v.ears.Listens(user) {
		return res
	}
	var body map[string]json.RawMessage
	var hls, audio string
	if json.Unmarshal(res.body, &body) != nil || json.Unmarshal(body["hlsUrl"], &hls) != nil || json.Unmarshal(body["audioUrl"], &audio) != nil {
		return res
	}
	_, query, _ := strings.Cut(audio, "?")
	link, _ := json.Marshal(vodLink{User: user, Video: video, Audio: query})
	to := "/api/twitch/heard/" + v.sign(vodHeard, string(link)) + "/"
	for name, from := range map[string]string{"hlsUrl": hls, "audioUrl": audio} {
		_, file, ok := strings.Cut(from, twitchHLS)
		if !ok {
			return res
		}
		body[name], _ = json.Marshal(to + file)
	}
	out, err := json.Marshal(body)
	if err != nil {
		return res
	}
	return liveResponse{res.status, out}
}

// numberPieces tells each segment of a playlist which piece it is. Its links are relative, so they come back here.
func numberPieces(playlist []byte) []byte {
	var out bytes.Buffer
	n := 0
	for line := range strings.Lines(string(playlist)) {
		if file, query, ok := strings.Cut(line, "?"); ok && line[0] != '#' {
			out.WriteString(file + "?" + vodPieceParam + strconv.Itoa(n) + "&" + query)
			n++
			continue
		}
		out.WriteString(line)
	}
	return out.Bytes()
}

func (s *Server) twitchHeard(w http.ResponseWriter, r *http.Request) {
	id, raw, _, ok := s.plugins.VerifyMedia(r.PathValue("token"))
	var link vodLink
	if !ok || id != vodHeard || s.vodSounds == nil || json.Unmarshal([]byte(raw), &link) != nil {
		httpx.Error(w, r, http.StatusForbidden, "media_link_invalid", "media_link_invalid")
		return
	}
	s.vodSounds.serve(w, r, link)
}

func (v *vodSounds) serve(w http.ResponseWriter, r *http.Request, link vodLink) {
	file, query := r.PathValue("file"), r.URL.RawQuery
	switch file {
	case "variant.m3u8":
		v.relay(w, r, file+"?"+query, numberPieces)
	case "master.m3u8":
		h := v.of(link)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), vodFetch)
			defer cancel()
			h.find(ctx, 0)
		}()
		v.relay(w, r, file+"?"+query, nil)
	case "segment.ts":
		first, rest, _ := strings.Cut(query, "&")
		n, isPiece := strings.CutPrefix(first, vodPieceParam)
		seq, err := strconv.Atoi(n)
		if !isPiece || err != nil || seq < 0 || !v.ears.Listens(link.User) {
			if isPiece {
				query = rest
			}
			v.relay(w, r, file+"?"+query, nil)
			return
		}
		h := v.of(link)
		if edit := h.quiet(r.Context(), seq); edit != nil {
			r.Header.Del("Range")
			v.relay(w, r, file+"?"+rest, edit)
			return
		}
		v.relay(w, r, file+"?"+rest, nil)
	default:
		httpx.Error(w, r, http.StatusNotFound, "not_found", "not_found")
	}
}

// quiet returns what silences a segment once its piece was heard, nil when there is nothing to silence. Renditions share
// one clock, so the piece tells where the segment is in the VOD.
func (h *vodHearing) quiet(ctx context.Context, seq int) func([]byte) []byte {
	h.ask(seq)
	fetch, cancel := context.WithTimeout(ctx, vodFetch)
	defer cancel()
	p, _, ok := h.find(fetch, seq)
	if !ok {
		return nil
	}
	spans := h.spans(ctx, seq, p.startMs, p.endMs)
	if len(spans) == 0 {
		return nil
	}
	h.pieces.Lock()
	clock, known := h.clocks[seq]
	h.pieces.Unlock()
	if !known {
		return nil
	}
	for i := range spans {
		spans[i].StartMs += clock.first - p.startMs
		spans[i].EndMs += clock.first - p.startMs
	}
	return func(segment []byte) []byte {
		clock.stream.Mute(segment, spans)
		return segment
	}
}

// relay answers with a file of the live service, changed by edit when there is one.
func (v *vodSounds) relay(w http.ResponseWriter, r *http.Request, file string, edit func([]byte) []byte) {
	if _, err := url.Parse(file); err != nil {
		httpx.Error(w, r, http.StatusBadRequest, "bad_request", "bad_request")
		return
	}
	res, err := v.live.openHLS(r.Context(), file, r)
	if err != nil {
		httpx.Error(w, r, http.StatusBadGateway, "live_service_unavailable", "live_service_unavailable")
		return
	}
	defer res.Body.Close()
	h := w.Header()
	for _, name := range append([]string{"Cache-Control"}, keptHeaders...) {
		if value := res.Header.Get(name); value != "" {
			h.Set(name, value)
		}
	}
	if edit == nil || res.StatusCode != http.StatusOK {
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
		return
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxVodSegment+1))
	if err != nil || len(body) > maxVodSegment {
		h.Del("Content-Length")
		httpx.Error(w, r, http.StatusBadGateway, "live_service_unavailable", "live_service_unavailable")
		return
	}
	body = edit(body)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Del("Accept-Ranges")
	w.Write(body)
}
