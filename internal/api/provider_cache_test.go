package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"typetype.dev/server/internal/bilibili"
)

type fakeBilibili struct {
	views   atomic.Int32
	refused atomic.Bool
}

func (f *fakeBilibili) RoundTrip(r *http.Request) (*http.Response, error) {
	body, status := `{"code":0,"data":{}}`, http.StatusOK
	switch path := r.URL.Path; {
	case strings.HasSuffix(path, "/spi"):
		body = `{"data":{"b_3":"a","b_4":"b"}}`
	case strings.HasSuffix(path, "/GenWebTicket"):
		body = `{"code":0,"data":{"ticket":"t","created_at":4000000000,"ttl":3600}}`
	case strings.HasSuffix(path, "/nav"):
		body = `{"data":{"wbi_img":{"img_url":"https://i/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i/4932caff0ff746eab6f01bf08b70ac45.png"}}}`
	case strings.HasSuffix(path, "/view"):
		f.views.Add(1)
		time.Sleep(30 * time.Millisecond)
		if f.refused.Load() {
			status = http.StatusPreconditionFailed
		}
		body = `{"data":{"title":"T","pages":[{"cid":7,"duration":9},{"cid":8,"duration":9}]}}`
	case strings.HasSuffix(path, "/playurl"):
		body = `{"data":{"dash":{"video":[{"id":80,"baseUrl":"https://v/` + r.URL.Query().Get("cid") + `"}]}}}`
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestTheSameVideoIsAskedOnceForEveryone(t *testing.T) {
	s, f := testCacheServer(t), &fakeBilibili{}
	s.bili = bilibili.NewClient(&http.Client{Transport: f})
	ctx := context.Background()
	bv := bilibili.AV2BV(time.Now().UnixNano() % 1e9)
	first, second := "bilibili:video:v1:"+bv+":1", "bilibili:video:v1:"+bv+":2"
	t.Cleanup(func() { s.Cache.Delete(ctx, first); s.Cache.Delete(ctx, second) })

	f.refused.Store(true)
	if _, err := s.bilibiliVideo(ctx, "https://www.bilibili.com/video/"+bv); !errors.Is(err, bilibili.ErrRiskControl) {
		t.Fatalf("the refusal was lost: %v", err)
	}
	f.refused.Store(false)
	f.views.Store(0)
	var wg sync.WaitGroup
	for _, link := range []string{"https://www.bilibili.com/video/" + bv, "https://www.bilibili.com/video/" + bv + "?p=1", "https://m.bilibili.com/video/" + bv + "?share=x"} {
		for range 4 {
			wg.Go(func() {
				if v, err := s.bilibiliVideo(ctx, link); err != nil || v.VideoOnly[0].URL != "https://v/7" {
					t.Errorf("%s: %+v, %v", link, v, err)
				}
			})
		}
	}
	wg.Wait()
	if n := f.views.Load(); n != 1 {
		t.Fatalf("Bilibili was asked %d times", n)
	}
	if v, err := s.bilibiliVideo(ctx, "https://www.bilibili.com/video/"+bv+"?p=2"); err != nil || v.VideoOnly[0].URL != "https://v/8" {
		t.Fatalf("another part: %+v, %v", v, err)
	}
	if _, err := s.bilibiliVideo(ctx, "https://www.bilibili.com/video/"+bv+"?p=x"); !errors.Is(err, bilibili.ErrUnavailable) {
		t.Fatalf("a part that is not a number: %v", err)
	}
}
