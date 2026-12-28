package youtube

import (
	"net/http"
	"testing"
)

func TestNewestShorts(t *testing.T) {
	const feed = `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns:yt="http://www.youtube.com/xml/schemas/2015" xmlns:media="http://search.yahoo.com/mrss/" xmlns="http://www.w3.org/2005/Atom">
 <title>Short videos</title><author><name>Tool shop</name></author>
 <entry><id>yt:video:aaaaaaaaaaa</id><yt:videoId>aaaaaaaaaaa</yt:videoId><title>Dovetails &amp; glue</title>
  <author><name>Tool shop</name><uri>https://www.youtube.com/channel/UCtool</uri></author>
  <published>2026-12-28T01:56:01+00:00</published>
  <media:group><media:title>Other</media:title><media:thumbnail url="https://i.ytimg.com/vi/aaaaaaaaaaa/hqdefault.jpg"/>
   <media:community><media:starRating count="363"/><media:statistics views="27762"/></media:community></media:group></entry>
 <entry><yt:videoId>bbbbbbbbbbb</yt:videoId><title></title></entry>
</feed>`
	asked := ""
	c := NewClientWithHTTP(&http.Client{Transport: routes{"/feeds/videos.xml": func(r *http.Request) *http.Response {
		asked = r.URL.Query().Get("playlist_id")
		return body(feed)(r)
	}}})
	got, err := c.NewestShorts(t.Context(), ChannelURL("UCtool"))
	if err != nil || len(got) != 1 || asked != "UUSHtool" {
		t.Fatalf("got %+v, %v, asked for %q", got, err, asked)
	}
	v := got[0]
	if v.URL != WatchURL("aaaaaaaaaaa") || v.Title != "Dovetails & glue" || v.UploaderURL != ChannelURL("UCtool") || v.UploaderName != "Tool shop" ||
		v.ViewCount != 27762 || v.Uploaded != 1798422961000 || !v.IsShortFormContent || v.ThumbnailURL == "" {
		t.Errorf("read as %+v", v)
	}
	if _, err := c.NewestShorts(t.Context(), "https://www.youtube.com/@toolshop"); err == nil {
		t.Error("a handle does not name the list")
	}
}
