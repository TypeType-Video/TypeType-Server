package api

import (
	"encoding/json"
	"testing"
	"time"

	"typetype.dev/server/internal/recommend"
	"typetype.dev/server/internal/youtube"
)

func videosOf(n int) []youtube.VideoItem {
	out := make([]youtube.VideoItem, n)
	for i, v := range feedOf(n).videos {
		out[i] = *v.VideoItem
	}
	return out
}

func recPoolOf(n int) recommend.Pool {
	feed := videosOf(n)
	return recommend.Pool{Subscriptions: feed[:n/2], Discovery: feed[n/2:], SourceByURL: map[string]recommend.Source{}}
}

func TestRecPoolReadDecodesOnlyChangedValues(t *testing.T) {
	s := testCacheServer(t)
	p := &recPools{s: s, building: map[string]chan struct{}{}}
	key := "test:rec-pool-read:" + time.Now().Format(time.RFC3339Nano)
	t.Cleanup(func() { s.Cache.Delete(t.Context(), key) })
	a, _ := json.Marshal(recPoolOf(40))
	s.Cache.Set(t.Context(), key, string(a), time.Minute)
	first, ok := p.read(t.Context(), key)
	second, ok2 := p.read(t.Context(), key)
	if !ok || !ok2 || first != second || len(first.Subscriptions) != 20 {
		t.Fatalf("unchanged value decoded again or lost: %v %v", ok, ok2)
	}
	p.store(t.Context(), key, recPoolOf(60), time.Minute)
	t.Cleanup(func() { s.Cache.Delete(t.Context(), key+":stale") })
	if third, ok := p.read(t.Context(), key); !ok || third == first || len(third.Subscriptions) != 30 {
		t.Fatal("changed value not decoded again")
	}
	s.Cache.Delete(t.Context(), key)
	if _, ok := p.read(t.Context(), key); ok {
		t.Fatal("deleted pool still read")
	}
}

func BenchmarkRecPoolDecode(b *testing.B) {
	raw, _ := json.Marshal(recPoolOf(600))
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	for b.Loop() {
		var pool recommend.Pool
		json.Unmarshal(raw, &pool)
	}
}

func TestShortsPagesCannotWriteIntoTheSharedFeed(t *testing.T) {
	all := videosOf(10)
	page, _ := pageOf(all, 0, 4)
	_ = append(page, all[9])
	if all[4].URL == all[9].URL {
		t.Fatal("appending to a page wrote into the feed")
	}
}

func TestPreparedPagesLeaveWithTheHistory(t *testing.T) {
	s := testCacheServer(t)
	s.recs = newRecPools(s)
	user := "forget-" + contentPlaybackNonce()
	for _, shorts := range []bool{false, true} {
		s.recs.store(t.Context(), poolKey(user, 0, shorts), recPoolOf(4), time.Minute)
	}
	s.forgetHomes(t.Context(), user)
	for _, shorts := range []bool{false, true} {
		for _, key := range []string{poolKey(user, 0, shorts), poolKey(user, 0, shorts) + ":stale"} {
			if _, ok := s.recs.read(t.Context(), key); ok {
				t.Errorf("%s is still there", key)
			}
		}
	}
}
