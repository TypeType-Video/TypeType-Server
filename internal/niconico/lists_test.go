package niconico

import (
	"encoding/json"
	"testing"
)

func TestParseListReadsMylistsAndSeries(t *testing.T) {
	for raw, want := range map[string]ListRef{
		"https://www.nicovideo.jp/mylist/20661414":              {ID: "20661414"},
		"https://www.nicovideo.jp/user/9937126/mylist/20661414": {ID: "20661414"},
		"https://sp.nicovideo.jp/series/213751/":                {Series: true, ID: "213751"},
		"https://www.nicovideo.jp/user/312011/series/213751":    {Series: true, ID: "213751"},
	} {
		if got, ok := ParseList(raw); !ok || got != want {
			t.Errorf("%s: got %+v %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"https://www.nicovideo.jp/watch/sm9", "https://www.nicovideo.jp/mylist/abc",
		"https://nicovideo.jp.evil.example/mylist/1", "https://www.youtube.com/playlist?list=PL123"} {
		if got, ok := ParseList(raw); ok {
			t.Errorf("%s: read as a list %+v", raw, got)
		}
	}
}

func TestReadListKeepsTheVideosThatStillExist(t *testing.T) {
	read := func(raw string, ref ListRef, page int) ListPage {
		var d map[string]any
		if err := json.Unmarshal([]byte(raw), &d); err != nil {
			t.Fatal(err)
		}
		return readList(d, ref, page)
	}
	mylist := `{"mylist":{"name":"Songs","owner":{"name":"Udon"},"totalItemCount":150,"items":[
{"status":"public","video":{"id":"sm1"}},{"status":"deleted","video":{"id":"sm2"}},{"status":"hidden","video":{"id":"sm3"}}]}}`
	l := read(mylist, ListRef{}, 1)
	if l.Title != "Songs" || l.Owner != "Udon" || l.Total != 150 || !l.More || len(l.Items) != 1 || l.Items[0]["id"] != "sm1" {
		t.Fatalf("mylist: %+v", l)
	}
	if read(mylist, ListRef{}, 2).More {
		t.Fatal("150 videos need only two pages")
	}
	series := `{"detail":{"title":"Covers","thumbnailUrl":"https://img.example/a.jpg","owner":{"user":{"nickname":"mokha"}}},"totalCount":1,
"items":[{"meta":{"id":"sm4"},"video":{"id":"sm4"}}]}`
	l = read(series, ListRef{Series: true}, 1)
	if l.Title != "Covers" || l.Owner != "mokha" || l.Cover == "" || l.More || len(l.Items) != 1 {
		t.Fatalf("series: %+v", l)
	}
}
