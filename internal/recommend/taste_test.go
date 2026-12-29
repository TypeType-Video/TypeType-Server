package recommend

import (
	"testing"
	"time"
)

func names(list []Tagged) string {
	out := ""
	for _, t := range list {
		out += t.Video.URL
	}
	return out
}

func beside(weight float64, videos ...Video) Neighbours {
	return Neighbours{Seed: Seed{URL: "seed", Weight: weight, Source: Theme}, Videos: videos}
}

func TestLikesAndDislikesWeighOnTheirChannel(t *testing.T) {
	now := time.Now()
	video := func(id, channel string) Video { return Video{URL: id, UploaderURL: channel, Uploaded: now.UnixMilli()} }
	p := &Profile{Disliked: map[string]bool{"no": true}, ChannelTaste: map[string]int{"good": 2, "bad": -1, "worse": -9}}
	near := []Neighbours{beside(1, video("1", "worse"), video("2", "bad"), video("3", "neutral"), video("4", "good"), video("no", "good"))}
	if got := names(Discover(p, nil, near, nil, 10, now)); got != "4321" && got != "432" {
		t.Fatalf("order %q", got)
	}
	if p.taste("worse") != -dislikeMalus*tasteCap || p.taste("") != 0 {
		t.Fatalf("a channel's weight must stay capped: %v", p.taste("worse"))
	}
}
