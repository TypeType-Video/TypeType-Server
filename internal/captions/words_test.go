package captions

import (
	"slices"
	"testing"
)

const track = "WEBVTT\nKind: captions\nLanguage: en\n\n" +
	"00:00:00.640 --> 00:00:02.550 align:start position:0%\n \nIt<00:00:00.840><c> isn&#39;t</c><00:00:01.120><c> [&nbsp;__&nbsp;]</c><00:00:01.120><c> at</c>\n\n" +
	"00:00:02.550 --> 00:00:02.560 align:start position:0%\nIt isn&#39;t [&nbsp;__&nbsp;]\n \n\n" +
	"01:00:02.560 --> 01:00:04.710 align:start position:0%\r\nIt isn&#39;t [&nbsp;__&nbsp;]\r\nalone\r\n"

func TestEachWordHasItsTime(t *testing.T) {
	want := []Word{{640, 840, "It"}, {840, 1120, "isn't"}, {1120, 1120, "[ __ ]"}, {1120, 2550, "at"}, {3_602_560, 3_604_710, "alone"}}
	if got := Read([]byte(track)); got.Language != "en" || !slices.Equal(got.Words, want) {
		t.Fatalf("got %+v", got)
	}
}

func TestATrackWithoutWordTimesHasNoWords(t *testing.T) {
	for _, s := range []string{"", "WEBVTT\n\n00:00:01.000 --> 00:00:04.000\nA whole sentence.\n", "<c>", "WEBVTT\n\nx --> y\n<c>a</c>\n\n",
		"WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n<c>\n\n"} {
		if got := Read([]byte(s)); len(got.Words) != 0 {
			t.Errorf("%q gives %+v", s, got)
		}
	}
}
