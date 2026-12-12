package api

import (
	"context"
	"net/http"

	"typetype.dev/server/internal/sabr"
)

// hlsLiveHeight is where YouTube's HLS stops for a live: what is above it only comes over SABR.
const hlsLiveHeight = 1080

func wantsLiveSabr(r *http.Request) bool { return r.URL.Query().Get("liveSabr") == "true" }

// addLiveSabr lists the SABR formats of a running live next to its HLS manifest, for a client that asked for them.
// A live that has nothing above the HLS one is left to HLS.
func (s *Server) addLiveSabr(ctx context.Context, id string, resp *streamResponse) {
	ctx, cancel := context.WithTimeout(ctx, sabrInfoTimeout)
	defer cancel()
	if in, err := s.Sabr.Token().Info(ctx, id); err == nil && beatsLiveHLS(in) {
		resp.VideoOnlyStreams, resp.AudioStreams = sabrStreams(id, in)
		applyAudioContract(resp)
	}
}

func beatsLiveHLS(in *sabr.Info) bool {
	if !in.RunningLive() {
		return false
	}
	for i := range in.Formats {
		if f := &in.Formats[i]; f.IsVideo() && min(f.Width, f.Height) > hlsLiveHeight && in.SelectVideo(f.Itag) != nil {
			return true
		}
	}
	return false
}

// youtubeSaysLive also asks the token session, which the bootstrap has alone and which still knows a live when
// YouTube refuses its page: without it the live would be listed as a video, in qualities that cannot play.
func youtubeSaysLive(pageRead, pageLive bool, in *sabr.Info) bool {
	if pageRead {
		return pageLive
	}
	return in != nil && in.Meta.IsLive
}

// liveFailure turns a failure worth waiting out for a video into a final one: the client has the HLS of the live to go
// to, and would stay black for as long as YouTube keeps the live from starting here.
func liveFailure(kind string) string {
	if kind == sabr.FailVideoBlocked {
		return kind
	}
	return sabr.FailContentMissing
}
