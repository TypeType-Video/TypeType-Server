package api

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"sync"
	"testing"
	"time"

	"typetype.dev/server/internal/db"
)

func TestTwitchLivesArePushedOnce(t *testing.T) {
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
	since := time.Now().Add(-time.Hour)
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"items":[{"id":"s1","title":"Speedrun","user":{"login":"Runner","displayName":"Runner","avatarUrl":"https://a/r.png"},
"startedAt":%q}],"hasMore":false}`, since.Add(10*time.Minute).Format(time.RFC3339))
	}))
	defer live.Close()
	t.Setenv("TWITCH_SERVICE_URL", live.URL)
	t.Setenv("TWITCH_SERVICE_SECRET", "test-only-secret")
	t.Setenv("TWITCH_TOKEN_ENCRYPTION_KEY", "test-only-twitch-key-0123456789abcdef")
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	rand.Read(auth)
	var mu sync.Mutex
	var got [][]byte
	phone := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, decryptPushForTest(t, body, ua, auth))
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	}))
	defer phone.Close()
	pushBlocked = func(netip.Addr) bool { return false }
	pushTLS = phone.Client().Transport.(*http.Transport).TLSClientConfig
	defer func() { pushBlocked, pushTLS = blockedPushAddress, nil }()
	s := &Server{DB: pool, twitch: newTwitch(), features: features{pushEnabled: true}}
	user := "twitch-push-test-" + contentPlaybackNonce()
	t.Cleanup(func() {
		for _, table := range []string{"twitch_accounts", "twitch_live_notifications", "twitch_live_notification_settings",
			"push_devices", "push_notification_deliveries"} {
			pool.Exec(ctx, "DELETE FROM "+table+" WHERE user_id = $1", user)
		}
		pool.Exec(ctx, "DELETE FROM push_notification_events WHERE event_type = $1 AND video_id = 's1'", twitchLiveType)
	})
	now := time.Now().UnixMilli()
	exec := func(q string, args ...any) {
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO twitch_accounts (user_id, encrypted_access_token, login, display_name, created_at, updated_at)
VALUES ($1, $2, 'viewer', 'Viewer', $3, $3)`, user, s.twitch.encrypt("access"), now)
	exec(`INSERT INTO twitch_live_notification_settings (user_id, enabled, watching_since, updated_at) VALUES ($1, TRUE, $2, $3)`,
		user, since.UnixMilli(), now)
	exec(`INSERT INTO push_devices (id, user_id, device_id, platform, endpoint, endpoint_hash, p256dh, auth_secret, created_at, updated_at)
VALUES ($1, $2, 'phone', 'android', $3, $1, $4, $5, $6, $6)`, "dev-"+user, user, phone.URL+"/up/1",
		base64.RawURLEncoding.EncodeToString(ua.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(auth), now)
	for range 2 {
		if err := s.pollTwitchLiveUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("want one push for one stream, got %d", len(got))
	}
	var p pushPayload
	if err := json.Unmarshal(got[0], &p); err != nil {
		t.Fatal(err)
	}
	if p.EventType != twitchLiveType || p.VideoID != "s1" || p.VideoURL != "https://www.twitch.tv/runner" || p.ChannelName != "Runner" ||
		p.Title != "Speedrun" || p.AccountID != user || p.ServiceName != "Twitch" || p.ChannelAvatarURL != "https://a/r.png" {
		t.Fatalf("payload %+v", p)
	}
}
