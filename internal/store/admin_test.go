package store

import (
	"context"
	"os"
	"strings"
	"testing"

	"typetype.dev/server/internal/db"
)

func TestPrivacyNoticeIsTrimmedAndBounded(t *testing.T) {
	blank := "   "
	s, err := normalizeAdmin(AdminSettings{PrivacyNotice: &blank})
	if err != nil || s.PrivacyNotice != nil {
		t.Fatalf("blank notice = %v, %v", s.PrivacyNotice, err)
	}
	text := "  Behind Cloudflare.  "
	if s, err = normalizeAdmin(AdminSettings{PrivacyNotice: &text}); err != nil || s.PrivacyNotice == nil || *s.PrivacyNotice != "Behind Cloudflare." {
		t.Fatalf("notice = %v, %v", s.PrivacyNotice, err)
	}
	long := strings.Repeat("é", MaxPrivacyNotice+1)
	if _, err = normalizeAdmin(AdminSettings{PrivacyNotice: &long}); err == nil {
		t.Fatal("a notice over the limit was accepted")
	}
	fits := strings.Repeat("é", MaxPrivacyNotice)
	if _, err = normalizeAdmin(AdminSettings{PrivacyNotice: &fits}); err != nil {
		t.Fatalf("a notice at the limit was refused: %v", err)
	}
}

func TestReturnYoutubeDislikeURLIsChecked(t *testing.T) {
	for in, want := range map[string]string{"  ": "", " http://ryd.lan:8080/ ": "http://ryd.lan:8080", "https://example.com/ryd": "https://example.com/ryd"} {
		s, err := normalizeAdmin(AdminSettings{ReturnYoutubeDislikeURL: &in})
		if err != nil || (s.ReturnYoutubeDislikeURL == nil) != (want == "") || want != "" && *s.ReturnYoutubeDislikeURL != want {
			t.Errorf("%q = %v, %v", in, s.ReturnYoutubeDislikeURL, err)
		}
	}
	for _, in := range []string{"ryd.lan", "file:///etc/passwd", "https://user:pass@example.com", "https://example.com/?videoId=1"} {
		if _, err := normalizeAdmin(AdminSettings{ReturnYoutubeDislikeURL: &in}); err == nil {
			t.Errorf("%q was accepted", in)
		}
	}
}

// TestPrivacyNoticeRoundTrip runs against the test database (TEST_DATABASE_URL): the notice is saved with the other
// settings and read back by a fresh cache.
func TestPrivacyNoticeRoundTrip(t *testing.T) {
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
	notice := "Behind Cloudflare. Logs kept 60 days."
	in := DefaultAdminSettings()
	in.PrivacyNotice = &notice
	if _, err := NewAdmin(pool).Upsert(ctx, in); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, "UPDATE admin_settings SET privacy_notice = NULL") })
	got, err := NewAdmin(pool).Get(ctx)
	if err != nil || got.PrivacyNotice == nil || *got.PrivacyNotice != notice || got.Name != in.Name {
		t.Fatalf("read back %+v, %v", got.PrivacyNotice, err)
	}
}
