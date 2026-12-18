package niconico

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const listPageSize = 100

var listPathRe = regexp.MustCompile(`^(?:/user/[0-9]{1,12})?/(mylist|series)/([0-9]{1,12})/?$`)

// ListRef names a mylist or a series.
type ListRef struct {
	Series bool
	ID     string
}

type ListPage struct {
	Title, Cover, Owner string
	Total               int64
	Items               []map[string]any
	More                bool
}

func (l ListRef) URL() string {
	if l.Series {
		return "https://www.nicovideo.jp/series/" + l.ID
	}
	return "https://www.nicovideo.jp/mylist/" + l.ID
}

func ParseList(raw string) (ListRef, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ListRef{}, false
	}
	h := strings.ToLower(u.Hostname())
	m := listPathRe.FindStringSubmatch(u.Path)
	if m == nil || h != "nicovideo.jp" && !strings.HasSuffix(h, ".nicovideo.jp") {
		return ListRef{}, false
	}
	return ListRef{Series: m[1] == "series", ID: m[2]}, true
}

// List reads one page of a mylist or a series, without the videos their author removed or hid.
func (c *Client) List(ctx context.Context, ref ListRef, page int) (ListPage, error) {
	kind := "mylists"
	if ref.Series {
		kind = "series"
	}
	d, err := c.nvapi(ctx, fmt.Sprintf("https://nvapi.nicovideo.jp/v2/%s/%s?pageSize=%d&page=%d", kind, ref.ID, listPageSize, page))
	if err != nil {
		return ListPage{}, err
	}
	return readList(d, ref, page), nil
}

func readList(d map[string]any, ref ListRef, page int) ListPage {
	list := d
	var out ListPage
	if ref.Series {
		out = ListPage{Title: s(d, "detail", "title"), Cover: s(d, "detail", "thumbnailUrl"), Owner: s(d, "detail", "owner", "user", "nickname"),
			Total: n(d, "totalCount")}
		if out.Owner == "" {
			out.Owner = s(d, "detail", "owner", "channel", "name")
		}
	} else {
		list, _ = d["mylist"].(map[string]any)
		out = ListPage{Title: s(list, "name"), Owner: s(list, "owner", "name"), Total: n(list, "totalItemCount")}
	}
	items, _ := list["items"].([]any)
	for _, x := range items {
		status := s(x, "status")
		if v, ok := dig(x, "video").(map[string]any); ok && status != "deleted" && status != "hidden" {
			out.Items = append(out.Items, v)
		}
	}
	out.More = len(items) > 0 && int64(page*listPageSize) < out.Total
	return out
}
