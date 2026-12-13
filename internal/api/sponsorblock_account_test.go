package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const sponsorTestVideo = "labvideo001"

func fakeSponsorBlock(t *testing.T) (*sponsorBlock, *atomic.Int32) {
	t.Helper()
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Write([]byte(`[{"videoID":"` + sponsorTestVideo + `","segments":[
{"segment":[10,20.5],"category":"sponsor","actionType":"skip","UUID":"abc"}]},{"videoID":"othervideo1","segments":[
{"segment":[1,2],"category":"intro","actionType":"skip","UUID":"def"}]}]`))
	}))
	t.Cleanup(srv.Close)
	return &sponsorBlock{client: srv.Client(), api: srv.URL + "/"}, &asked
}

func TestSponsorSegmentsCarryTheIDVotesNeed(t *testing.T) {
	sb, _ := fakeSponsorBlock(t)
	segs, err := sb.fetch(context.Background(), sponsorTestVideo)
	if err != nil || len(segs) != 1 {
		t.Fatalf("segments %v, err %v", segs, err)
	}
	if segs[0].UUID != "abc" || segs[0].StartTime != 10_000 || segs[0].EndTime != 20_500 {
		t.Fatalf("unexpected segment %+v", segs[0])
	}
}

func TestRenewedSegmentsAreKeptAndNotAskedInARow(t *testing.T) {
	sb, asked := fakeSponsorBlock(t)
	sb.renewed.put(sponsorTestVideo, []sponsorSegment{})
	if segs, _, ok := sb.renewed.get(sponsorTestVideo); !ok || len(segs) != 0 {
		t.Fatal("the renewed segments were not kept")
	}
	if _, err := sb.renew(context.Background(), sponsorTestVideo); err != nil || asked.Load() != 0 {
		t.Fatalf("asked %d times right after a renewal, err %v", asked.Load(), err)
	}
	for i := range sponsorRenewedMax + 10 {
		sb.renewed.put(string(rune('a'+i%26))+strings.Repeat("x", i), nil)
	}
	if len(sb.renewed.items) > sponsorRenewedMax {
		t.Fatalf("%d videos kept", len(sb.renewed.items))
	}
}

func TestAnAccountKeepsOneSponsorBlockIdentity(t *testing.T) {
	s, user, call := accountTest(t, (*Server).sponsorBlockRoutes)
	t.Cleanup(func() {
		s.DB.Exec(context.Background(), "DELETE FROM sponsorblock_identities WHERE user_id = $1", user)
	})
	read := func() string {
		w := call("GET", "/sponsorblock/identity", "")
		var got struct {
			UserID string `json:"userId"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("identity answered %d %s", w.Code, w.Body)
		}
		return got.UserID
	}
	first := read()
	if !sponsorUserRe.MatchString(first) || read() != first {
		t.Fatalf("identity %q is not stable", first)
	}
	own := strings.Repeat("a1", 18)
	if w := call("PUT", "/sponsorblock/identity", `{"userId":" `+own+` "}`); w.Code != http.StatusOK || read() != own {
		t.Fatalf("the given identity was not kept: %d", w.Code)
	}
	if w := call("PUT", "/sponsorblock/identity", `{"userId":"short"}`); w.Code != http.StatusBadRequest || read() != own {
		t.Fatalf("a short identity answered %d", w.Code)
	}
}
