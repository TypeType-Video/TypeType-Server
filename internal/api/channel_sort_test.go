package api

import "testing"

func TestYoutubeChannelSort(t *testing.T) {
	channel := "https://www.youtube.com/channel/UCDAck-gFPTrgTx_qp59-bQA"
	for _, c := range []struct {
		url, sort, want string
		ok              bool
	}{
		{channel, "", "", true},
		{channel, " Popular ", "popular", true},
		{channel, "oldest", "oldest", true},
		{channel + "/streams", "popular", "", true},
		{channel + "/search?query=docker", "oldest", "", true},
		{channel, "random", "", false},
	} {
		if got, ok := youtubeChannelSort(c.url, c.sort); got != c.want || ok != c.ok {
			t.Errorf("%s %q: got %q %v", c.url, c.sort, got, ok)
		}
	}
}
