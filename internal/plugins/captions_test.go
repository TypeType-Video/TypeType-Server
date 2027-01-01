package plugins

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"typetype.dev/server/internal/captions"
)

func TestThePluginReadsTheCaptionsOfItsPiece(t *testing.T) {
	m := earsManager(t, http.NotFound)
	hears(t, m, "ear-captions", "captions")
	hear := func(read func(context.Context) (captions.Track, bool)) ([]Moment, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return m.Hear(ctx, "ear-captions", clip, Piece{Captions: read})
	}
	words := []captions.Word{{StartMs: 4000, EndMs: 5000}, {StartMs: 4900, EndMs: 5100}, {StartMs: 19_900, EndMs: 20_500}, {StartMs: 20_000, EndMs: 20_500}}
	got, ok := hear(func(context.Context) (captions.Track, bool) { return captions.Track{Words: words}, true })
	if want := []Moment{{4900, 5100}, {19_900, 20_500}}; !ok || !slices.Equal(got, want) {
		t.Fatalf("words %v %v", got, ok)
	}
	if got, ok := hear(func(context.Context) (captions.Track, bool) { return captions.Track{Words: words[:1]}, true }); !ok || len(got) != 0 {
		t.Fatalf("a piece with no words: %v %v", got, ok)
	}
	if _, ok := hear(nil); ok {
		t.Fatal("captions nobody can read are ready")
	}
	started := time.Now()
	_, ok = hear(func(ctx context.Context) (captions.Track, bool) { <-ctx.Done(); return captions.Track{}, false })
	if took := time.Since(started); ok || took < 700*time.Millisecond || took > time.Second {
		t.Fatalf("late captions: %v after %s", ok, took)
	}
}
