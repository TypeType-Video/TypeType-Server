package api

import (
	"encoding/json"
	"net/url"
	"testing"

	"typetype.dev/server/internal/sabr"
)

func TestResumeFromMatchesTheWebPlayer(t *testing.T) {
	cases := []struct{ saved, duration, want int64 }{
		{0, 600_000, 0},
		{4_999, 600_000, 0},
		{95_000, 600_000, 95_000},
		{590_000, 600_000, 0},
		{3_420_000, 3_600_000, 0},
		{3_400_000, 3_600_000, 3_400_000},
		{95_000, 0, 95_000},
	}
	for _, c := range cases {
		if got := resumeFrom(c.saved, c.duration); got != c.want {
			t.Fatalf("resumeFrom(%d, %d) = %d, want %d", c.saved, c.duration, got, c.want)
		}
	}
}

func TestLinkOrSavedStart(t *testing.T) {
	cases := []struct {
		query string
		want  int64
	}{
		{"", 0},
		{"t=65", 65_000},
		{"t=65s&savedMs=9000", 65_000},
		{"savedMs=95000", 95_000},
		{"savedMs=590000", 0},
		{"savedMs=-4", 0},
		{"t=soon&savedMs=95000", 0},
	}
	for _, c := range cases {
		q, err := url.ParseQuery(c.query)
		if err != nil {
			t.Fatal(err)
		}
		if got := linkOrSavedStart(q, 600_000); got != c.want {
			t.Fatalf("linkOrSavedStart(%q) = %d, want %d", c.query, got, c.want)
		}
	}
}

func TestDefaultWebAudioIsTheFirstListedStreamOfTheDefaultTrack(t *testing.T) {
	info := func(formats string) *sabr.Info {
		var in sabr.Info
		if err := json.Unmarshal([]byte(formats), &in.Formats); err != nil {
			t.Fatal(err)
		}
		return &in
	}
	single := info(`[
		{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":130000},
		{"itag":251,"mimeType":"audio/webm; codecs=\"opus\"","bitrate":143000},
		{"itag":258,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":389000},
		{"itag":328,"mimeType":"audio/mp4; codecs=\"ec-3\"","bitrate":385000}]`)
	if got := defaultWebAudio("x", single, false); got == nil || got.Itag != 140 {
		t.Fatalf("single track: got %+v, want itag 140", got)
	}
	dubbed := info(`[
		{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":130000,"audioTrack":{"id":"de.3","displayName":"German"}},
		{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":131000,"audioTrack":{"id":"en.4","displayName":"English original"}},
		{"itag":251,"mimeType":"audio/webm; codecs=\"opus\"","bitrate":143000,"audioTrack":{"id":"en.4","displayName":"English original"}}]`)
	got := defaultWebAudio("x", dubbed, false)
	if got == nil || got.AudioTrackID() == nil || *got.AudioTrackID() != "en.4" || got.Itag != 140 {
		t.Fatalf("dubbed: got %+v, want the original track at itag 140", got)
	}
}

func TestEarlySessionLeavesOutTheCodecsTheBrowserLacks(t *testing.T) {
	var in sabr.Info
	if err := json.Unmarshal([]byte(`[
		{"itag":136,"mimeType":"video/mp4; codecs=\"avc1.4d401f\"","bitrate":2000000,"height":720,"qualityLabel":"720p"},
		{"itag":247,"mimeType":"video/webm; codecs=\"vp9\"","bitrate":1500000,"height":720,"qualityLabel":"720p"},
		{"itag":140,"mimeType":"audio/mp4; codecs=\"mp4a.40.2\"","bitrate":130000},
		{"itag":251,"mimeType":"audio/webm; codecs=\"opus\"","bitrate":143000}]`), &in.Formats); err != nil {
		t.Fatal(err)
	}
	if got := defaultWebVideo(&in, 1080, false); got == nil || got.Itag != 136 {
		t.Fatalf("got %+v, want H.264 136", got)
	}
	if got := defaultWebVideo(&in, 1080, true); got == nil || got.Itag != 247 {
		t.Fatalf("got %+v, want VP9 247", got)
	}
	if got := defaultWebAudio("x", &in, true); got == nil || got.Itag != 251 {
		t.Fatalf("got %+v, want Opus 251", got)
	}
}

func TestDefaultWebVideoLeavesHDRToHDRDisplays(t *testing.T) {
	var in sabr.Info
	if err := json.Unmarshal([]byte(`[
		{"itag":315,"mimeType":"video/webm; codecs=\"vp9\"","bitrate":26879488,"height":2160,"qualityLabel":"2160p60"},
		{"itag":337,"mimeType":"video/webm; codecs=\"vp09.02.51.10.01.09.16.09.00\"","bitrate":29319624,"height":2160,"qualityLabel":"2160p60 HDR"}]`), &in.Formats); err != nil {
		t.Fatal(err)
	}
	if got := defaultWebVideo(&in, 2160, false); got == nil || got.Itag != 315 {
		t.Fatalf("got %+v, want the SDR 315", got)
	}
}
