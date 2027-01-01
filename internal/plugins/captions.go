package plugins

import (
	"context"
	"time"
)

const maxCaptionsWaitMs = 10_000

// CaptionsRequest asks for the words the captions of the video have in the piece of sound being heard. The first
// request for a video makes the server download them. WaitMs is how long to wait for them; 0 takes what is there.
type CaptionsRequest struct {
	WaitMs int64 `json:"waitMs,omitempty"`
}

// CaptionsPage has the words of the piece and of the sound before it. Ready is false while the captions are on their
// way, and when the video has none.
type CaptionsPage struct {
	Ready    bool          `json:"ready"`
	Language string        `json:"language,omitempty"`
	Words    []CaptionWord `json:"words"`
	Error    *PluginReport `json:"error,omitempty"`
}

// CaptionWord is a word as the captions write it, on the video's clock: [ __ ] stands for a word YouTube hides.
type CaptionWord struct {
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
	Text    string `json:"text"`
}

func noCaptions(code, detail string) CaptionsPage {
	return CaptionsPage{Words: []CaptionWord{}, Error: &PluginReport{Code: code, Detail: detail}}
}

func readCaptions(ctx context.Context, s *callState, _ *session, req CaptionsRequest) CaptionsPage {
	a := s.account
	if a.answerBy.IsZero() {
		return noCaptions("no_sound", "tt_captions only works while the plugin hears a piece of sound")
	}
	out := CaptionsPage{Words: []CaptionWord{}}
	if a.piece.Captions == nil {
		return out
	}
	until := time.Now().Add(time.Duration(min(max(req.WaitMs, 0), maxCaptionsWaitMs)) * time.Millisecond)
	if until.After(a.answerBy) {
		until = a.answerBy
	}
	ctx, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	track, ready := a.piece.Captions(ctx)
	out.Ready, out.Language = ready, track.Language
	for _, w := range track.Words {
		if w.EndMs > a.clip.StartMs-a.clip.LeadMs && w.StartMs < a.clip.EndMs {
			out.Words = append(out.Words, CaptionWord(w))
		}
	}
	return out
}
