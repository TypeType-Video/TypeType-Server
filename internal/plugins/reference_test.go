package plugins

import (
	"reflect"
	"strings"
	"testing"
)

func TestReferenceListsEveryTypeAndField(t *testing.T) {
	var b strings.Builder
	Reference(&b)
	out := b.String()
	for _, v := range refTypes {
		if !strings.Contains(out, "\n### "+reflect.TypeOf(v).Name()+"\n") {
			t.Errorf("no section for %s", reflect.TypeOf(v).Name())
		}
	}
	for _, want := range []string{
		"| `search` | search | [SearchRequest](#searchrequest) | [SearchPage](#searchpage) |",
		"| `hls` | string | optional |",
		"| `files` | list of [StreamFile](#streamfile) | optional |",
		"| `url` | string | yes |",
		"| Response size | 4 MiB |",
		"| Memory per instance | 64 MiB |",
		"| Store lifetime | 1 h by default, 24 h at most |",
		"| Time per call | 10 s |",
		"| `playback` | playback | [PlaybackRequest](#playbackrequest) | ignored |",
		"| `tt_socket_open` | [SocketOpen](#socketopen) | [HostResult](#hostresult) |",
		"| `speed` | number | optional |",
		"| Account setting types | `string`, `bool`, `secret` |",
		"| Sockets per user | 2 |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("reference lacks %q", want)
		}
	}
	if strings.Contains(out, "| `ChannelItem`") {
		t.Error("embedded types must be flattened into their fields")
	}
}
