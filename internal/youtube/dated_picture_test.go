package youtube

import "testing"

func TestFixURLKeepsAPictureThatStays(t *testing.T) {
	for in, want := range map[string]string{
		"https://i.ytimg.com/vi/aqz-KE-bpKQ/hq720_custom_3.jpg?sqp=abc&rs=def":  "https://i.ytimg.com/vi/aqz-KE-bpKQ/hq720.jpg",
		"//i.ytimg.com/vi/aqz-KE-bpKQ/hqdefault_custom_1.jpg?sqp=abc":           "https://i.ytimg.com/vi/aqz-KE-bpKQ/hqdefault.jpg",
		"https://i9.ytimg.com/vi_webp/aqz-KE-bpKQ/hq720_custom_12.webp?sqp=abc": "https://i9.ytimg.com/vi_webp/aqz-KE-bpKQ/hq720.webp",
		"https://i.ytimg.com/vi/aqz-KE-bpKQ/hq720.jpg?sqp=abc&rs=def":           "https://i.ytimg.com/vi/aqz-KE-bpKQ/hq720.jpg?sqp=abc&rs=def",
		"https://i.ytimg.com/vi/aqz-KE-bpKQ/hq720_2.jpg?sqp=abc":                "https://i.ytimg.com/vi/aqz-KE-bpKQ/hq720_2.jpg?sqp=abc",
		"https://yt3.ggpht.com/a_custom_1.jpg?s=88":                             "https://yt3.ggpht.com/a_custom_1.jpg?s=88",
		"http://i.ytimg.com/vi/aqz-KE-bpKQ/hqdefault.jpg":                       "https://i.ytimg.com/vi/aqz-KE-bpKQ/hqdefault.jpg",
	} {
		if got := FixURL(in); got != want {
			t.Errorf("FixURL(%q) = %q, want %q", in, got, want)
		}
	}
}
