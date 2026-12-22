package bilibili

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// provider answers like the Bilibili API; the page and stream requests of a video wait for each other when together
// is set, so a client that sends one after the other times out.
type provider struct {
	mu       sync.Mutex
	asked    []string
	cid      string
	together chan struct{}
}

func (p *provider) RoundTrip(r *http.Request) (*http.Response, error) {
	p.mu.Lock()
	path := r.URL.Path
	p.asked = append(p.asked, path[strings.LastIndex(path, "/")+1:]+" "+r.URL.Query().Get("cid"))
	p.mu.Unlock()
	body := `{"code":0,"data":{}}`
	switch {
	case strings.HasSuffix(path, "/spi"):
		body = `{"code":0,"data":{"b_3":"a","b_4":"b"}}`
	case strings.HasSuffix(path, "/GenWebTicket"):
		body = `{"code":0,"data":{"ticket":"t","created_at":4000000000,"ttl":3600,"nav":{"img":"https://i/a.png","sub":"https://i/b.png"}}}`
	case strings.HasSuffix(path, "/nav"):
		body = `{"code":0,"data":{"wbi_img":{"img_url":"https://i/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i/4932caff0ff746eab6f01bf08b70ac45.png"}}}`
	case strings.HasSuffix(path, "/related"):
		body = `{"code":0,"data":[{"bvid":"BV17x411w7KC","cid":279786}]}`
	case strings.HasSuffix(path, "/view"):
		p.meet()
		body = `{"code":0,"data":{"title":"T","cid":` + p.cid + `,"pages":[{"cid":` + p.cid + `,"part":"one","duration":9},{"cid":5,"part":"two","duration":8}]}}`
	case strings.HasSuffix(path, "/playurl"):
		p.meet()
		body = `{"code":0,"data":{"dash":{"video":[{"id":80,"baseUrl":"https://v/` + r.URL.Query().Get("cid") + `.m4s"}]}}}`
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (p *provider) meet() {
	if p.together == nil {
		return
	}
	select {
	case p.together <- struct{}{}:
	case <-p.together:
	case <-time.After(2 * time.Second):
	}
}

func (p *provider) count(prefix string) (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.asked {
		if strings.HasPrefix(a, prefix) {
			n++
		}
	}
	return n
}

func TestAVideoSeenInAListSendsBothRequestsAtOnce(t *testing.T) {
	p := &provider{cid: "279786"}
	c := NewClient(&http.Client{Transport: p})
	if _, err := c.Related(context.Background(), "BV1xx411c7mD"); err != nil {
		t.Fatal(err)
	}
	p.together = make(chan struct{})
	began := time.Now()
	v, err := c.Video(context.Background(), "https://www.bilibili.com/video/BV17x411w7KC")
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(began) > time.Second {
		t.Fatal("the stream request waited for the page")
	}
	if len(v.VideoOnly) != 1 || v.VideoOnly[0].URL != "https://v/279786.m4s" || p.count("playurl") != 1 {
		b, _ := json.Marshal(v)
		t.Fatalf("video %s, %d stream requests", b, p.count("playurl"))
	}
}

func TestAReplacedVideoIsAskedAgainWithItsNewID(t *testing.T) {
	p := &provider{cid: "42"}
	c := NewClient(&http.Client{Transport: p})
	c.cids.put("BV17x411w7KC", 279786)
	v, err := c.Video(context.Background(), "https://www.bilibili.com/video/BV17x411w7KC?p=1")
	if err != nil || v.VideoOnly[0].URL != "https://v/42.m4s" {
		t.Fatalf("%+v, %v", v, err)
	}
	views := p.count("view")
	if cid, err := c.CID(context.Background(), "https://www.bilibili.com/video/BV17x411w7KC"); err != nil || cid != 42 || p.count("view") != views {
		t.Fatalf("the comments of an open video: id %d, %v, %d page requests more", cid, err, p.count("view")-views)
	}
	if cid, err := c.CID(context.Background(), "https://www.bilibili.com/video/BV17x411w7KC?p=2"); err != nil || cid != 5 {
		t.Fatalf("the comments of the second part: id %d, %v", cid, err)
	}
}

func TestAnotherPartUsesItsOwnID(t *testing.T) {
	p := &provider{cid: "279786"}
	c := NewClient(&http.Client{Transport: p})
	c.cids.put("BV17x411w7KC", 279786)
	v, err := c.Video(context.Background(), "https://www.bilibili.com/video/BV17x411w7KC?p=2")
	if err != nil || v.VideoOnly[0].URL != "https://v/5.m4s" || p.count("playurl") != 1 {
		t.Fatalf("%+v, %v, %d stream requests", v, err, p.count("playurl"))
	}
	if _, err := c.Video(context.Background(), "https://www.bilibili.com/video/BV17x411w7KC?p=3"); err == nil {
		t.Fatal("a part that does not exist was opened")
	}
}

func TestTheOldestIDsAreForgotten(t *testing.T) {
	var m cidMemory
	for i := range int64(3 * cidsPerGeneration) {
		m.put(AV2BV(i+1), i+1)
	}
	if len(m.recent)+len(m.old) > 2*cidsPerGeneration || m.get(AV2BV(1)) != 0 || m.get(AV2BV(3*cidsPerGeneration)) == 0 {
		t.Fatalf("%d ids kept", len(m.recent)+len(m.old))
	}
}
