package recommend

import (
	"testing"
	"time"
)

func TestLikesAndDislikesWeighOnTheirChannel(t *testing.T) {
	now := time.Now()
	video := func(id, channel string) Tagged {
		return Tagged{Video: Video{URL: id, UploaderURL: channel, Uploaded: now.UnixMilli()}, Source: Exploration}
	}
	p := &Profile{Disliked: map[string]bool{"no": true}, ChannelTaste: map[string]int{"good": 2, "bad": -1, "worse": -9}}
	pool := BuildPool(p, nil, []Tagged{video("1", "worse"), video("2", "bad"), video("3", "neutral"), video("4", "good"), video("no", "good")}, IntentAuto, now)
	got := ""
	for _, v := range pool.Discovery {
		got += v.URL
	}
	if got != "4321" {
		t.Fatalf("order %q", got)
	}
	if p.taste("worse") != -dislikeMalus*tasteCap || p.taste("") != 0 {
		t.Fatalf("a channel's weight must stay capped: %v", p.taste("worse"))
	}
}
