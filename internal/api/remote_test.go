package api

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const tvA = "tv-living-room-1"

func TestRemoteTVsStayWithinTheirAccount(t *testing.T) {
	h := newRemoteHub()
	_, _, ok := h.connect("alice", tvA, "Living room", false)
	if !ok {
		t.Fatal("connect refused")
	}
	if got := h.list("bob"); len(got) != 0 {
		t.Fatalf("bob sees %v", got)
	}
	if r := h.send("bob", tvA, remoteCommand{Kind: "play"}); r != sendNoTV {
		t.Fatalf("bob could command alice's TV: %v", r)
	}
	if _, _, ok := h.watch("bob", tvA); ok {
		t.Fatal("bob could follow alice's TV")
	}
	if h.publish("bob", remoteState{DeviceID: tvA, Name: "Hijack"}) {
		t.Fatal("bob could publish for alice's TV")
	}
	if got := h.list("alice"); len(got) != 1 || got[0].Name != "Living room" {
		t.Fatalf("alice sees %v", got)
	}
}

func TestRemoteStateReachesThePhoneThenGone(t *testing.T) {
	h := newRemoteHub()
	_, gen, _ := h.connect("alice", tvA, "Living room", false)
	ch, first, ok := h.watch("alice", tvA)
	if !ok || !strings.Contains(string(first), `"name":"Living room"`) {
		t.Fatalf("first state %s", first)
	}
	h.publish("alice", remoteState{DeviceID: tvA, Screen: "player", PositionMs: 4200, DurationMs: 60000, Playing: true,
		Video: &remoteVideo{URL: "https://www.youtube.com/watch?v=x", Title: "A video"}})
	e := <-ch
	var st remoteState
	if e.name != "state" || json.Unmarshal(e.data, &st) != nil || st.Screen != "player" || st.PositionMs != 4200 || st.Name != "Living room" {
		t.Fatalf("state event %s %s", e.name, e.data)
	}
	h.publish("alice", remoteState{DeviceID: tvA, Screen: "nowhere"})
	if e = <-ch; !strings.Contains(string(e.data), `"screen":"player"`) {
		t.Fatalf("an unknown screen replaced the last one: %s", e.data)
	}
	h.disconnect("alice", tvA, gen)
	if e = <-ch; e.name != "gone" {
		t.Fatalf("expected gone, got %s", e.name)
	}
	if len(h.list("alice")) != 0 {
		t.Fatal("TV still listed after its stream closed")
	}
}

func TestRemoteCommandsAreChecked(t *testing.T) {
	pos, back, far := int64(3000), int64(-10000), int64(10_000_000)
	ok := []remoteCommand{
		{Kind: "play"}, {Kind: "pause"}, {Kind: "wake"}, {Kind: "seek", PositionMs: &pos}, {Kind: "skip", SkipMs: &back},
		{Kind: "open", URL: "https://www.youtube.com/watch?v=x"}, {Kind: "open", URL: "https://www.youtube.com/watch?v=x", PositionMs: &pos}, {Kind: "key", Key: "ok"}, {Kind: "key", Key: "volume_up"}, {Kind: "key", Key: "mute"}, {Kind: "text", Text: "lofi"},
		{Kind: "rename", Name: "  Bedroom   TV "},
		{Kind: "queue", Video: &remoteVideo{URL: "https://www.youtube.com/watch?v=x", Title: "Long video", Thumbnail: "https://i.ytimg.com/vi/x/hq.jpg"}},
		{Kind: "queue_next", Video: &remoteVideo{URL: "https://www.nicovideo.jp/watch/sm9"}},
	}
	for _, c := range ok {
		if !c.valid() {
			t.Fatalf("refused %+v", c)
		}
	}
	bad := []remoteCommand{
		{Kind: "reboot"}, {Kind: "seek"}, {Kind: "skip", SkipMs: &far}, {Kind: "open", URL: "javascript:alert(1)"}, {Kind: "open", URL: "https://www.youtube.com/watch?v=x", PositionMs: &back},
		{Kind: "key", Key: "power"}, {Kind: "text", Text: strings.Repeat("a", 201)}, {Kind: "rename", Name: "   "},
		{Kind: "queue"}, {Kind: "queue", URL: "https://www.youtube.com/watch?v=x"}, {Kind: "queue_next", Video: &remoteVideo{URL: "file:///etc/passwd"}},
		{Kind: "queue", Video: &remoteVideo{URL: "https://www.youtube.com/watch?v=x", Thumbnail: "javascript:alert(1)"}},
	}
	for _, c := range bad {
		if c.valid() {
			t.Fatalf("accepted %+v", c)
		}
	}
	q := remoteCommand{Kind: "queue", Video: &remoteVideo{URL: "https://www.youtube.com/watch?v=x", Title: "  " + strings.Repeat("t", 400), Channel: " Channel ", DurationSeconds: -5}}
	if !q.valid() || len([]rune(q.Video.Title)) != 300 || q.Video.Channel != "Channel" || q.Video.DurationSeconds != 0 {
		t.Fatalf("queued video not cleaned: %+v", q.Video)
	}
	c := remoteCommand{Kind: "rename", Name: "  Bedroom   TV " + strings.Repeat("x", 60)}
	if !c.valid() || !strings.HasPrefix(c.Name, "Bedroom TV ") || len([]rune(c.Name)) != remoteNameMax {
		t.Fatalf("rename not cleaned: %q", c.Name)
	}
}

func TestRemoteLimits(t *testing.T) {
	h := newRemoteHub()
	clock := time.Unix(1000, 0)
	h.now = func() time.Time { return clock }
	commands, _, _ := h.connect("alice", tvA, "TV", false)
	go func() {
		for range commands {
		}
	}()
	for i := 0; i < h.perSec; i++ {
		if r := h.send("alice", tvA, remoteCommand{Kind: "play"}); r != sent {
			t.Fatalf("command %d refused: %v", i, r)
		}
	}
	if r := h.send("alice", tvA, remoteCommand{Kind: "play"}); r != sendTooFast {
		t.Fatalf("command over the limit accepted: %v", r)
	}
	clock = clock.Add(time.Second)
	if r := h.send("alice", tvA, remoteCommand{Kind: "play"}); r != sent {
		t.Fatalf("limit not reset after a second: %v", r)
	}
	for i := 1; i < h.limit; i++ {
		if _, _, ok := h.connect("alice", "tv-number-"+strings.Repeat("x", i), "TV", false); !ok {
			t.Fatalf("TV %d refused", i)
		}
	}
	if _, _, ok := h.connect("alice", "tv-one-too-many", "TV", false); ok {
		t.Fatal("more TVs than the limit")
	}
	if _, _, ok := h.connect("alice", tvA, "TV again", false); !ok {
		t.Fatal("a known TV could not reconnect at the limit")
	}
}

func TestRemoteReconnectKeepsWatchersAndIgnoresTheOldStream(t *testing.T) {
	h := newRemoteHub()
	old, oldGen, _ := h.connect("alice", tvA, "Living room", false)
	ch, _, _ := h.watch("alice", tvA)
	_, _, _ = h.connect("alice", tvA, "", false)
	if _, open := <-old; open {
		t.Fatal("old command stream still open")
	}
	<-ch
	h.disconnect("alice", tvA, oldGen)
	if got := h.list("alice"); len(got) != 1 || got[0].Name != "Living room" {
		t.Fatalf("the old stream closing removed the new one: %v", got)
	}
}

func TestRemoteCommandTravelsFromPhoneToTV(t *testing.T) {
	s := &Server{remote: newRemoteHub(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	as := func(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { next(w, r, "alice") }
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /remote/tv/commands", as(s.remoteTVCommands))
	mux.HandleFunc("POST /remote/devices/{deviceId}/commands", as(s.remoteCommand))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/remote/tv/commands?deviceId=" + tvA + "&name=Salon")
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %v %v", err, resp)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	next := func() string {
		for lines.Scan() {
			if l := lines.Text(); strings.HasPrefix(l, "data: ") {
				return strings.TrimPrefix(l, "data: ")
			}
		}
		return ""
	}
	next()
	if got := s.remote.list("alice"); len(got) != 1 || got[0].Name != "Salon" {
		t.Fatalf("TV not listed: %v", got)
	}
	post, err := http.Post(srv.URL+"/remote/devices/"+tvA+"/commands", "application/json", strings.NewReader(`{"kind":"key","key":"down"}`))
	if err != nil || post.StatusCode != http.StatusNoContent {
		t.Fatalf("command: %v %v", err, post)
	}
	if got := next(); got != `{"kind":"key","key":"down"}` {
		t.Fatalf("TV received %q", got)
	}
	queued := `{"kind":"queue_next","video":{"url":"https://www.youtube.com/watch?v=x","title":"Long video","channel":"Someone","thumbnail":"","durationSeconds":5400}}`
	post, err = http.Post(srv.URL+"/remote/devices/"+tvA+"/commands", "application/json", strings.NewReader(queued))
	if err != nil || post.StatusCode != http.StatusNoContent {
		t.Fatalf("queue: %v %v", err, post)
	}
	if got := next(); got != queued {
		t.Fatalf("TV received %q", got)
	}
	for _, open := range []string{
		`{"kind":"open","url":"https://www.youtube.com/watch?v=x"}`,
		`{"kind":"open","positionMs":150000,"url":"https://www.youtube.com/watch?v=x"}`,
	} {
		post, err = http.Post(srv.URL+"/remote/devices/"+tvA+"/commands", "application/json", strings.NewReader(open))
		if err != nil || post.StatusCode != http.StatusNoContent {
			t.Fatalf("open: %v %v", err, post)
		}
		if got := next(); got != open {
			t.Fatalf("TV received %q", got)
		}
	}
	bad, _ := http.Post(srv.URL+"/remote/devices/"+tvA+"/commands", "application/json", strings.NewReader(`{"kind":"key","key":"power"}`))
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad command: %d", bad.StatusCode)
	}
	gone, _ := http.Post(srv.URL+"/remote/devices/tv-not-here-1/commands", "application/json", strings.NewReader(`{"kind":"play"}`))
	if gone.StatusCode != http.StatusNotFound {
		t.Fatalf("offline TV: %d", gone.StatusCode)
	}
}

func TestRemoteClosedAppIsListedAndTakesAVideo(t *testing.T) {
	h := newRemoteHub()
	_, _, _ = h.connect("alice", tvA, "Living room", false)
	h.publish("alice", remoteState{DeviceID: tvA, Screen: "player", PositionMs: 4200, Playing: true, Video: &remoteVideo{URL: "https://www.youtube.com/watch?v=x"}})
	ch, _, _ := h.watch("alice", tvA)
	commands, _, _ := h.connect("alice", tvA, "", true)
	got := h.list("alice")
	if len(got) != 1 || got[0].Screen != "standby" || got[0].Video != nil || got[0].Playing || got[0].Name != "Living room" {
		t.Fatalf("closed TV listed as %+v", got)
	}
	if e := <-ch; e.name != "state" || !strings.Contains(string(e.data), `"screen":"standby"`) {
		t.Fatalf("the phone heard %s %s", e.name, e.data)
	}
	if r := h.send("alice", tvA, remoteCommand{Kind: "open", URL: "https://www.youtube.com/watch?v=y"}); r != sent {
		t.Fatalf("closed TV refused the video: %v", r)
	}
	if c := <-commands; !strings.Contains(string(c), "watch?v=y") {
		t.Fatalf("the TV heard %s", c)
	}
	h.publish("alice", remoteState{DeviceID: tvA, Screen: "home"})
	if e := <-ch; !strings.Contains(string(e.data), `"screen":"home"`) {
		t.Fatalf("the phone lost the TV while it opened: %s %s", e.name, e.data)
	}
}
