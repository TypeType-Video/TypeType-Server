package portability

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHiddenAndDislikedVideosSurviveTheTypeTypeArchive(t *testing.T) {
	dir := t.TempDir()
	spool := func(records ...*Record) *Spool {
		s, err := CreateSpool(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Delete)
		for _, r := range records {
			if fresh, err := s.Write(r); err != nil || !fresh {
				t.Fatalf("%s %s: fresh %v, %v", r.Value, r.Metadata, fresh, err)
			}
		}
		return s
	}
	const url = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	from := spool(
		&Record{Type: TypeContentFilter, Kind: "hiddenVideo", Value: url, Metadata: []byte(`{"place":"continue"}`), CreatedAt: 1},
		&Record{Type: TypeContentFilter, Kind: "hiddenVideo", Value: url, Metadata: []byte(`{"place":"subscriptions"}`), CreatedAt: 2},
		&Record{Type: TypeContentFilter, Kind: "blockedVideo", Value: url, CreatedAt: 3},
		&Record{Type: TypeFavorite, Video: &Video{URL: url}, FavoritedAt: 4},
		&Record{Type: TypeDislike, VideoURL: url, CreatedAt: 5},
	)
	var out bytes.Buffer
	if err := (typeTypeAdapter{}).Encode(from, &out, []Category{Favorites, ContentFilters}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "backup.json")
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := NewInput(path, "backup.json", "application/json")
	if err != nil {
		t.Fatal(err)
	}
	back := spool()
	if err := (typeTypeAdapter{}).Decode(in, back); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range []Category{ContentFilters, Favorites} {
		if err := back.ForEach(c, func(r *Record) error {
			got = append(got, r.Type+r.Kind+string(r.Metadata)+strings.Repeat("+", int(r.CreatedAt+r.FavoritedAt)))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	want := `contentFilterblockedVideo+++ contentFilterhiddenVideo{"place":"continue"}+ contentFilterhiddenVideo{"place":"subscriptions"}++ favorite++++ dislike+++++`
	if strings.Join(got, " ") != want {
		t.Fatalf("got %s", strings.Join(got, " "))
	}
}
