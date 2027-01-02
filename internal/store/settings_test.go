package store

import (
	"context"
	"os"
	"reflect"
	"testing"

	"typetype.dev/server/internal/db"
)

// TestSettingsRoundTrip runs against the test database (TEST_DATABASE_URL): the columns written and the columns read
// are two separate lists, and a value in the wrong place would show here.
func TestSettingsRoundTrip(t *testing.T) {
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
	const user = "settings-round-trip"
	t.Cleanup(func() { pool.Exec(ctx, "DELETE FROM settings WHERE user_id = $1", user) })
	in := DefaultSettings()
	in.AmbientLight, in.AmbientLightSubtle = true, true
	in.AmbientLightSpread, in.AmbientLightBlur, in.AmbientLightBrightness = 40, 30, 120
	in.Muted = true
	in.ShortsAutoAdvance, in.ShortsLearning = false, false
	in.HideMusicOnHome = true
	in.DefaultSearchCategory = "videos"
	saved, err := UpsertSettings(ctx, pool, user, in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := GetSettings(ctx, pool, user)
	if err != nil || !reflect.DeepEqual(got, saved) {
		t.Fatalf("read back %+v, saved %+v, %v", got, saved, err)
	}
	if !got.AmbientLightSubtle || got.AmbientLightBrightness != 120 || !got.Muted || got.ShortsAutoAdvance || got.ShortsLearning || !got.HideMusicOnHome || got.DefaultSearchCategory != "videos" {
		t.Fatalf("settings came back as %+v", got)
	}
}

func TestNormalizeKeepsSupportedVideoGridColumns(t *testing.T) {
	for _, columns := range []int{0, 4, 5, 6, 7} {
		s := Settings{VideoGridColumns: columns}
		s.Normalize()
		if s.VideoGridColumns != columns {
			t.Fatalf("%d columns became %d", columns, s.VideoGridColumns)
		}
	}
	for _, columns := range []int{1, 3, 8} {
		s := Settings{VideoGridColumns: columns}
		s.Normalize()
		if s.VideoGridColumns != 0 {
			t.Fatalf("%d columns should fall back to auto, got %d", columns, s.VideoGridColumns)
		}
	}
}

func TestNormalizeKeepsKnownSearchCategories(t *testing.T) {
	for sent, want := range map[string]string{"videos": "videos", "channels": "channels", "playlists": "playlists", "": "all", "music": "all"} {
		s := Settings{DefaultSearchCategory: sent}
		s.Normalize()
		if s.DefaultSearchCategory != want {
			t.Errorf("%q became %q, want %q", sent, s.DefaultSearchCategory, want)
		}
	}
}
