package bilibili

import "testing"

func TestParseListReadsEveryFormOfAListAddress(t *testing.T) {
	season, series := ListRef{Mid: "546195", ID: "1903592"}, ListRef{Series: true, Mid: "546195", ID: "4684427"}
	for raw, want := range map[string]ListRef{
		"https://space.bilibili.com/546195/lists/1903592?type=season":                                          season,
		"https://space.bilibili.com/546195/lists/4684427?type=series":                                          series,
		"https://space.bilibili.com/546195/channel/collectiondetail?sid=1903592":                               season,
		"https://space.bilibili.com/546195/channel/seriesdetail?sid=4684427&ctype=0":                           series,
		"https://www.bilibili.com/medialist/play/546195?business=space_collection&business_id=1903592":         season,
		"https://www.bilibili.com/medialist/play/546195?business=space_series&business_id=4684427&desc=1":      series,
		"https://www.bilibili.com/medialist/play/?business=space_collection&business_id=1903592&mid=546195":    season,
		" https://www.bilibili.com/medialist/play/546195?business=space_collection&business_id=1903592&oid=1 ": season,
	} {
		if got, ok := ParseList(raw); !ok || got != want {
			t.Errorf("%s: got %+v %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"https://space.bilibili.com/546195", "https://space.bilibili.com/546195/lists/1903592",
		"https://space.bilibili.com/546195/lists/x?type=season", "https://bilibili.com.evil.example/1/lists/2?type=season",
		"https://www.bilibili.com/video/BV18fhb65EGs", "https://www.youtube.com/playlist?list=PL123",
		"https://www.bilibili.com/medialist/play/1?business=space_series&business_id=1%26mid%3D2"} {
		if got, ok := ParseList(raw); ok {
			t.Errorf("%s: read as a list %+v", raw, got)
		}
	}
	for _, ref := range []ListRef{season, series} {
		if got, ok := ParseList(ref.URL()); !ok || got != ref {
			t.Errorf("%s does not read back: %+v %v", ref.URL(), got, ok)
		}
	}
}
