package recommend

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

func tasteFor(titles ...string) (*ShortsTaste, int64) {
	taste, at := NewShortsTaste(), time.Now().UnixMilli()
	for i, title := range titles {
		taste.Learn(ShortWatch{URL: fmt.Sprintf("https://www.youtube.com/shorts/pair%07d", i), Title: title, Duration: 30, Watched: 30, At: at})
	}
	return taste, at
}

func TestTwoWordsAlwaysTogetherAreOneSubject(t *testing.T) {
	taste, at := tasteFor("AURA FARMING", "Bro is aura farming again", "Ultimate aura farming moment")
	liked := taste.LikedSubjects(8, at)
	if !slices.Contains(liked, "aura farming") || slices.Contains(liked, "farming") || slices.Contains(liked, "aura") {
		t.Errorf("searched for %q", liked)
	}
	bound := taste.bound(at)
	if v := taste.subjectLiked("farming", bound, at); v > 0 {
		t.Errorf("a shelf of farms is liked %v", v)
	}
	farm, aura := taste.wordLiked("farming", []string{"farming", "tractor"}, bound, at), taste.wordLiked("farming", []string{"aura", "farming"}, bound, at)
	if farm > aura/2 {
		t.Errorf("farming alone %v, next to aura %v", farm, aura)
	}
}

func TestAWordLikedInManyTitlesStaysASubject(t *testing.T) {
	taste, at := tasteFor("Crispy chicken", "Chicken burger", "Chicken noodles", "Spicy chicken")
	if liked := taste.LikedSubjects(8, at); liked[0] != "chicken" {
		t.Errorf("searched for %q", liked)
	}
	if v := taste.subjectLiked("chicken", taste.bound(at), at); v < 0.5 {
		t.Errorf("the shelf searched for chicken is liked %v", v)
	}
}

func TestOneTitleBindsNothing(t *testing.T) {
	taste, at := tasteFor("Garden pond")
	if bound := taste.bound(at); len(bound) != 0 {
		t.Errorf("bound %v after one title", bound)
	}
}

func TestATasteKeptBeforePairsStillLearns(t *testing.T) {
	var taste ShortsTaste
	if err := json.Unmarshal([]byte(`{"w":{},"c":{},"t":{},"u":[[0,0],[0,0],[0,0],[0,0]],"n":0,"v":[]}`), &taste); err != nil {
		t.Fatal(err)
	}
	taste.Learn(ShortWatch{URL: "https://www.youtube.com/shorts/aaaaaaaaaaa", Title: "Aura farming", Duration: 30, Watched: 30, At: 1})
	if len(taste.Pairs) != 1 {
		t.Errorf("pairs %v", taste.Pairs)
	}
}
