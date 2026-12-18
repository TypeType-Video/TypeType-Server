package youtube

import (
	"encoding/json"
	"testing"
)

func endScreenPlayer(t *testing.T, elements string) map[string]any {
	t.Helper()
	var p map[string]any
	if err := json.Unmarshal([]byte(`{"endscreen":{"endscreenRenderer":{"elements":[`+elements+`]}}}`), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

const placed = `"startMs":"590000","endMs":"610000","left":0.02,"top":0.45,"width":0.33,"aspectRatio":1.77`

func TestEndScreenReadsAVideoWithItsTimingAndPlace(t *testing.T) {
	got := parseEndScreen(endScreenPlayer(t, `{"endscreenElementRenderer":{"id":"a","style":"VIDEO",
		"title":{"simpleText":"Next one"},
		"image":{"thumbnails":[{"url":"https://i.ytimg.com/vi/x/default.jpg","width":120},{"url":"https://i.ytimg.com/vi/x/mq.jpg","width":320}]},
		`+placed+`,"endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/watch?v=x&pp=0gcJCQoB"}}}}}`))
	want := EndScreenItem{ID: "a", Type: "video", Title: "Next one", URL: "https://www.youtube.com/watch?v=x",
		ThumbnailURL: "https://i.ytimg.com/vi/x/mq.jpg", StartMs: 590000, EndMs: 610000, Left: 0.02, Top: 0.45, Width: 0.33, AspectRatio: 1.77}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %+v", got)
	}
}

func TestEndScreenOpensTheDestinationOfAnExternalLink(t *testing.T) {
	got := parseEndScreen(endScreenPlayer(t, `{"endscreenElementRenderer":{"id":"b","style":"WEBSITE",`+placed+`,
		"endpoint":{"urlEndpoint":{"url":"https://www.youtube.com/redirect?q=https%3A%2F%2Fexample.org%2Fpage"}}}}`))
	if len(got) != 1 || got[0].URL != "https://example.org/page" || got[0].Type != "website" {
		t.Fatalf("got %+v", got)
	}
}

func TestEndScreenKeepsOnlyWhatAClientCanPlaceAndOpen(t *testing.T) {
	video := `"endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/watch?v=y"}}}`
	got := parseEndScreen(endScreenPlayer(t, `
		{"endscreenElementRenderer":{"id":"soon","style":"VIDEO","startMs":"soon","endMs":"610000","left":0.1,"top":0.1,"width":0.3,"aspectRatio":1.77,`+video+`}},
		{"somethingElse":{}},
		{"endscreenElementRenderer":{"id":"future","style":"FUTURE_KIND",`+placed+`,`+video+`}},
		{"endscreenElementRenderer":{"id":"outside","style":"VIDEO","startMs":"1","endMs":"2","left":1.4,"top":0.1,"width":0.3,"aspectRatio":1.77,`+video+`}},
		{"endscreenElementRenderer":{"id":"plain","style":"WEBSITE",`+placed+`,"endpoint":{"urlEndpoint":{"url":"http://example.org/"}}}},
		{"endscreenElementRenderer":{"id":"ok","style":"CHANNEL",`+placed+`,"endpoint":{"commandMetadata":{"webCommandMetadata":{"url":"/@someone"}}}}}`))
	if len(got) != 1 || got[0].ID != "ok" || got[0].URL != "https://www.youtube.com/@someone" {
		t.Fatalf("got %+v", got)
	}
}

func TestEndScreenIsEmptyWithoutOne(t *testing.T) {
	if got := parseEndScreen(map[string]any{}); got != nil {
		t.Fatalf("got %+v", got)
	}
}
