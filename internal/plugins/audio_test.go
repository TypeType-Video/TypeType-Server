package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"typetype.dev/server/internal/captions"
	"typetype.dev/server/internal/db"
)

const earsID = "dev.typetype.ears"

// earsManager has the plugin that hears registered, with its local service answered by service.
func earsManager(t *testing.T, service http.HandlerFunc) *Manager {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	lockPluginSystem(t, pool)
	m := NewManager(pool, &MemoryKV{}, quiet, Options{CacheDir: filepath.Join(fixtureDir, "manager"), AccountKey: []byte("ids")})
	ts := httptest.NewServer(service)
	t.Cleanup(ts.Close)
	m.rt.env.local.Transport = &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, ts.Listener.Addr().String())
	}}
	mod, err := m.rt.Load(ctx, build(t, "ears", "ears"), map[string]any{"service": []any{"speech:8000"}})
	if err != nil {
		t.Fatal(err)
	}
	m.on.Store(true)
	m.register(FirstServiceID+901, mod)
	t.Cleanup(func() {
		pool.Exec(ctx, "DELETE FROM plugin_accounts WHERE plugin_id = $1", earsID)
		m.unregister(earsID)
	})
	return m
}

func hears(t *testing.T, m *Manager, user, mode string) {
	t.Helper()
	change := AccountChange{Acknowledged: true, Accept: []string{PermAudio}, Settings: map[string]any{"mode": mode}}
	if err := m.SetAccount(context.Background(), user, earsID, change); err != nil {
		t.Fatal(err)
	}
}

var clip = AudioClip{VideoURL: "https://example.org/v", Piece: 2, StartMs: 10_000, EndMs: 20_000, LeadMs: 5000}

func hearWithin(m *Manager, user string, limit time.Duration, sound []byte) ([]Moment, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return m.Hear(ctx, user, clip, Piece{Sound: sound})
}

func TestOnlyWhoAcceptedIsHeard(t *testing.T) {
	m := earsManager(t, http.NotFound)
	hears(t, m, "ear-user", "")
	if err := m.SetAccount(context.Background(), "ear-none", earsID, AccountChange{Acknowledged: true}); err != nil {
		t.Fatal(err)
	}
	if !m.Listens("ear-user") || m.Listens("ear-none") || m.Listens("somebody") || m.Listens("") || (*Manager)(nil).Listens("ear-user") {
		t.Fatal("only the user who accepted the sound is heard")
	}
	got, ok := hearWithin(m, "ear-user", 5*time.Second, []byte("sound"))
	if !ok || !slices.Equal(got, []Moment{{13_000, 15_000}}) {
		t.Fatalf("moments %v %v", got, ok)
	}
	if got, _ := hearWithin(m, "ear-none", 5*time.Second, nil); got != nil {
		t.Fatalf("heard without consent: %v", got)
	}
	if !m.Hears() || (*Manager)(nil).Hears() {
		t.Fatal("a plugin in service hears")
	}
	m.links.drop(earsID, "ear-user")
	if m.Listens("ear-user") {
		t.Fatal("still heard after the plugin was turned off")
	}
}

func TestASenselessAnswerChangesNothing(t *testing.T) {
	m := earsManager(t, http.NotFound)
	for _, mode := range []string{"outside", "backwards", "trap"} {
		hears(t, m, "ear-"+mode, mode)
		if got, ok := hearWithin(m, "ear-"+mode, 5*time.Second, nil); ok || got != nil {
			t.Errorf("%s: %v %v", mode, got, ok)
		}
	}
	long := json.RawMessage(`{"mute":[` + fmt.Sprintf("%0*d", 1, 0) + `]}`)
	if _, err := clip.check(long); err == nil {
		t.Error("a number is not a moment")
	}
	many := AudioAnswer{Mute: slices.Repeat([]Moment{{11_000, 12_000}}, maxMoments+1)}
	raw, _ := json.Marshal(many)
	if _, err := clip.check(raw); err == nil {
		t.Error("too many moments pass")
	}
}

func TestThePluginSendsTheSoundToItsService(t *testing.T) {
	sound := make([]byte, 400<<10)
	for i := range sound {
		sound[i] = byte(i * 7)
	}
	m := earsManager(t, func(w http.ResponseWriter, r *http.Request) {
		f, h, err := r.FormFile("file")
		if err != nil || r.FormValue("model") != "small" || h.Filename != "piece.aac" || h.Header.Get("Content-Type") != audioMime {
			http.Error(w, "not the form", http.StatusBadRequest)
			return
		}
		if b, _ := io.ReadAll(f); string(b) != string(sound) || r.ContentLength < int64(len(sound)) {
			http.Error(w, "not the sound", http.StatusBadRequest)
			return
		}
		w.Write([]byte(`[{"startMs":11000,"endMs":11500}]`))
	})
	hears(t, m, "ear-ask", "ask")
	got, ok := hearWithin(m, "ear-ask", 8*time.Second, sound)
	if !ok || !slices.Equal(got, []Moment{{11_000, 11_500}}) {
		t.Fatalf("moments %v %v", got, ok)
	}
	if use := m.ByID(earsID).usage.snapshot(permissions); use[PermAudio].Calls != 1 || use[PermLocal].Calls != 1 {
		t.Fatalf("counted %+v", use)
	}
}

func TestTheSoundOnlyGoesToALocalAddress(t *testing.T) {
	form := []FormField{{Name: "file", FileName: "a.aac", Sound: true}}
	ctx, rt := context.Background(), testRuntime(Limits{})
	if r := rt.env.fetch.send(ctx, Policy{Fetch: []string{"example.org"}}, FetchRequest{Method: "POST", URL: "https://example.org/", Form: form}, true); r.Error == nil || r.Error.Code != "bad_request" {
		t.Fatalf("a public host: %+v", r)
	}
	local := Policy{Local: []string{"speech:8000"}}
	for name, req := range map[string]FetchRequest{
		"no sound now":    {Form: form},
		"another body":    {Form: form[:0:0], Body: "x", BodyBase64: "eA=="},
		"form and body":   {Form: []FormField{{Name: "a", Value: "b"}}, Body: "x"},
		"too many fields": {Form: make([]FormField, maxFormFields+1)},
	} {
		req.Method, req.URL = "POST", "http://speech:8000/"
		if r := fetchLocal(ctx, http.DefaultClient, local, req, nil); r.Error == nil || r.Error.Code != "bad_request" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if _, _, _, err := formBody(append(form, form...), []byte("s")); err == nil {
		t.Error("the sound goes twice")
	}
}

func TestASilentServiceCostsThreePiecesThenNothing(t *testing.T) {
	var asked atomic.Int32
	m := earsManager(t, func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	})
	hears(t, m, "ear-slow", "ask")
	sound := []byte("sound")
	for i := range deafAfter {
		if _, ok := hearWithin(m, "ear-slow", 400*time.Millisecond, sound); ok {
			t.Fatalf("piece %d was heard", i)
		}
	}
	started := time.Now()
	if _, ok := hearWithin(m, "ear-slow", 5*time.Second, sound); ok || time.Since(started) > 100*time.Millisecond || asked.Load() != deafAfter {
		t.Fatalf("the next piece waited %s, %d requests", time.Since(started), asked.Load())
	}
	p := m.ByID(earsID)
	if state, _ := p.breaker.snapshot(time.Now()); state != CircuitClosed || p.breaker.failures != 0 {
		t.Fatalf("the service's silence was blamed on the plugin: %s, %d failures", state, p.breaker.failures)
	}
}

func TestAPieceWaitsItsTurnAsLongAsItHasTime(t *testing.T) {
	busy := make(chan struct{})
	m := earsManager(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		<-busy
		io.WriteString(w, `{}`)
	})
	hears(t, m, "ear-busy", "ask")
	hears(t, m, "ear-next", "")
	p := m.ByID(earsID)
	var wg sync.WaitGroup
	for range audioAtOnce {
		wg.Go(func() { hearWithin(m, "ear-busy", 8*time.Second, []byte("sound")) })
	}
	for len(p.ears) < audioAtOnce {
		time.Sleep(10 * time.Millisecond)
	}
	hears(t, m, "ear-asks", "ask")
	started := time.Now()
	if _, ok := hearWithin(m, "ear-asks", audioNeeds+100*time.Millisecond, []byte("sound")); ok || time.Since(started) > time.Second {
		t.Fatalf("asked its service with no room, for %s", time.Since(started))
	}
	for _, captioned := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(context.Background(), audioNeeds+100*time.Millisecond)
		piece := Piece{Sound: []byte("sound")}
		if captioned {
			piece.Captions = func(context.Context) (captions.Track, bool) { return captions.Track{}, false }
		}
		got, ok := m.Hear(ctx, "ear-next", clip, piece)
		cancel()
		if ok != captioned || len(got) != 1 {
			t.Fatalf("captions %v: what needs no service needs no room, and the rest is heard later: %v %v", captioned, got, ok)
		}
	}
	time.AfterFunc(2500*time.Millisecond, func() { close(busy) })
	if got, ok := hearWithin(m, "ear-next", 8*time.Second, []byte("sound")); !ok || len(got) != 1 {
		t.Fatalf("a piece with time left was given up: %v %v", got, ok)
	}
	wg.Wait()
}

func TestThePauseDoublesAndEnds(t *testing.T) {
	var p pause
	now := time.Now()
	for range deafAfter - 1 {
		p.note(now, false)
	}
	if !p.open(now) {
		t.Fatal("two failures are not enough")
	}
	for _, want := range []time.Duration{1, 2, 4, 8, 8} {
		p.note(now, false)
		if p.open(now.Add(want*time.Minute-time.Second)) || !p.open(now.Add(want*time.Minute)) {
			t.Fatalf("want a pause of %d min", want)
		}
		now = now.Add(want * time.Minute)
	}
	p.note(now, true)
	p.note(now, false)
	if !p.open(now) {
		t.Fatal("one success forgets the failures")
	}
}

func TestTheAdminSilencesAPluginThatHears(t *testing.T) {
	m := earsManager(t, http.NotFound)
	hears(t, m, "ear-denied", "")
	m.ByID(earsID).module().deny([]string{PermAudio})
	if m.Listens("ear-denied") || m.Hears() {
		t.Fatal("still heard after the admin refused the sound")
	}
	if got, _ := hearWithin(m, "ear-denied", time.Second, nil); got != nil {
		t.Fatalf("moments %v", got)
	}
}
