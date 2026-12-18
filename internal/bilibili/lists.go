package bilibili

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const listPageSize = 30

var listIDRe = regexp.MustCompile(`^[0-9]{1,20}$`)

// ListRef names a collection (season) or a series of a member's space.
type ListRef struct {
	Series  bool
	Mid, ID string
}

type ListPage struct {
	Title, Cover string
	Mid, Total   int64
	Items        []map[string]any
	More         bool
}

func (l ListRef) URL() string {
	business := "space_collection"
	if l.Series {
		business = "space_series"
	}
	return "https://www.bilibili.com/medialist/play/" + l.Mid + "?business=" + business + "&business_id=" + l.ID
}

// ParseList reads space lists (/lists/ID?type=), the older channel pages (?sid=) and medialist addresses.
func ParseList(raw string) (ListRef, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ListRef{}, false
	}
	h := strings.ToLower(u.Hostname())
	if h != "bilibili.com" && !strings.HasSuffix(h, ".bilibili.com") {
		return ListRef{}, false
	}
	q := u.Query()
	seg := strings.Split(strings.Trim(u.Path, "/"), "/")
	ref := ListRef{Mid: q.Get("mid")}
	for _, s := range seg {
		if ref.Mid == "" && listIDRe.MatchString(s) {
			ref.Mid = s
		}
	}
	kind := q.Get("business")
	ref.ID = q.Get("business_id")
	switch {
	case kind != "":
	case strings.HasSuffix(u.Path, "/channel/collectiondetail"):
		kind, ref.ID = "space_collection", q.Get("sid")
	case strings.HasSuffix(u.Path, "/channel/seriesdetail"):
		kind, ref.ID = "space_series", q.Get("sid")
	case len(seg) == 3 && seg[1] == "lists":
		kind, ref.ID = map[string]string{"season": "space_collection", "series": "space_series"}[q.Get("type")], seg[2]
	}
	ref.Series = kind == "space_series"
	if kind != "space_collection" && kind != "space_series" || !listIDRe.MatchString(ref.ID) || ref.Mid != "" && !listIDRe.MatchString(ref.Mid) {
		return ListRef{}, false
	}
	return ref, true
}

// List reads one page of a collection or series. A series answers its name and its owner on another address.
func (c *Client) List(ctx context.Context, ref ListRef, page int) (ListPage, error) {
	pn, ps := strconv.Itoa(page), strconv.Itoa(listPageSize)
	var meta map[string]any
	u := "https://api.bilibili.com/x/polymer/web-space/seasons_archives_list?season_id=" + ref.ID + "&sort_reverse=false&page_num=" + pn + "&page_size=" + ps
	if ref.Series {
		res, err := c.Get(ctx, "https://api.bilibili.com/x/series/series?series_id="+ref.ID, spaceReferer)
		if err != nil {
			return ListPage{}, err
		}
		if err := codeErr(res, "series"); err != nil {
			return ListPage{}, err
		}
		meta = obj(res, "data", "meta")
		u = "https://api.bilibili.com/x/series/archives?mid=" + strconv.FormatInt(num(meta["mid"]), 10) + "&series_id=" + ref.ID +
			"&only_normal=true&sort=desc&pn=" + pn + "&ps=" + ps
	}
	res, err := c.Get(ctx, u, spaceReferer)
	if err != nil {
		return ListPage{}, err
	}
	if err := codeErr(res, "list"); err != nil {
		return ListPage{}, err
	}
	data := obj(res, "data")
	if !ref.Series {
		meta = obj(data, "meta")
	}
	out := ListPage{Title: str(meta, "name"), Cover: str(meta, "cover"), Mid: num(meta["mid"]), Total: num(meta["total"])}
	for _, x := range arr(data, "archives") {
		if o, ok := x.(map[string]any); ok {
			out.Items = append(out.Items, o)
		}
	}
	out.More = len(out.Items) > 0 && int64(page*listPageSize) < out.Total
	return out, nil
}
