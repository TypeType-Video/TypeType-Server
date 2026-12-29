package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/netguard"
)

const (
	browserUA  = "Mozilla/5.0 (Linux; Android 13; Pixel 7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Mobile Safari/537.36"
	bilibiliUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36"
)

var twitchChatImageHosts = map[string]bool{"cdn.betterttv.net": true, "cdn.7tv.app": true, "cdn.frankerfacez.com": true}

func hostIs(host, suffix string) bool { return host == suffix || strings.HasSuffix(host, "."+suffix) }

// proxyProvider is providerForProxyHost: only the CDNs of the supported services go through the proxy.
func proxyProvider(rawHost string) string {
	h := strings.TrimRight(strings.ToLower(rawHost), ".")
	switch {
	case hostIs(h, "googlevideo.com"), hostIs(h, "ytimg.com"), hostIs(h, "ggpht.com"), h == "yt3.googleusercontent.com":
		return "youtube"
	case hostIs(h, "bilivideo.com"), hostIs(h, "bilivideo.cn"), hostIs(h, "hdslb.com"), hostIs(h, "live.bilibili.com"),
		h == "upos-hz-mirrorakam.akamaized.net":
		return "bilibili"
	case hostIs(h, "nicovideo.jp"), hostIs(h, "nimg.jp"):
		return "niconico"
	case h == "static-cdn.jtvnw.net", twitchChatImageHosts[h]:
		return "twitch"
	}
	return ""
}

func validateProxyURL(raw string) (*url.URL, string) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "Malformed URL"
	}
	if u.Scheme == "" {
		return nil, "Missing URL scheme"
	}
	if strings.ToLower(u.Scheme) != "https" {
		return nil, "Unsupported URL scheme: " + strings.ToLower(u.Scheme)
	}
	if u.User != nil {
		return nil, "URL credentials are not allowed"
	}
	if u.Hostname() == "" {
		return nil, "Missing URL host"
	}
	if p := u.Port(); p != "" && p != "443" {
		return nil, "Unsupported proxy port"
	}
	if proxyProvider(u.Hostname()) == "" {
		return nil, "Unsupported proxy host"
	}
	return u, ""
}

func newProxyClient(youtubeProxy string) *http.Client {
	direct := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: netguard.PublicOnly}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &http.Client{Transport: withYoutubeEgress(direct, youtubeProxy), CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if _, msg := validateProxyURL(req.URL.String()); msg != "" {
			return errors.New(msg)
		}
		return nil
	}}
}

var trackingParams = regexp.MustCompile(`[&?](cpn|pppid)=[^&]*`)
var googlevideoURL = regexp.MustCompile(`https://[a-z0-9.\-]+\.googlevideo\.com/\S+`)

var copyBufs = sync.Pool{New: func() any { b := make([]byte, 64<<10); return &b }}

func (s *Server) proxyRoutes(rt *Router) {
	rt.Handle("GET", "/proxy", s.zones.proxy.Limit(nil, s.proxy))
	rt.Handle("GET", "/proxy/nicovideo", s.zones.proxy.Limit(nil, s.nicoVideoProxy))
	rt.Handle("GET", "/proxy/image", s.zones.storyboard.Limit(nil, func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("url")
		if !r.URL.Query().Has("url") {
			plain(w, r, http.StatusBadRequest, "Missing 'url' parameter")
			return
		}
		u, err := url.Parse(raw)
		if err != nil || strings.ToLower(u.Hostname()) != "i.ytimg.com" || !strings.HasPrefix(strings.ToLower(u.Path), "/sb/") {
			plain(w, r, http.StatusBadRequest, "Not a storyboard URL")
			return
		}
		s.proxy(w, r)
	}))
}

func (s *Server) proxy(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	if raw == "" {
		plain(w, r, http.StatusBadRequest, "Missing 'url' parameter")
		return
	}
	fetch, _, _ := strings.Cut(raw, "#")
	target, msg := validateProxyURL(fetch)
	if msg != "" {
		httpx.Error(w, r, http.StatusBadRequest, msg, "error")
		return
	}
	clean := trackingParams.ReplaceAllString(target.String(), "")
	rangeHeader := r.Header.Get("Range")
	provider := proxyProvider(target.Hostname())
	isImageHost := hostIs(target.Hostname(), "ytimg.com") || hostIs(target.Hostname(), "ggpht.com") || hostIs(target.Hostname(), "googleusercontent.com")
	key := ""
	if rangeHeader == "" && isImageHost {
		key = imageKey(raw)
		if img, ok := s.keptImage(r.Context(), key); ok {
			img.write(w)
			return
		}
	}
	ctx := r.Context()
	if key != "" {
		// Others may be waiting on this image: a viewer who leaves does not take it away from them.
		ctx = context.WithoutCancel(ctx)
	}
	if rangeHeader == "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", clean, nil)
	if provider == "bilibili" {
		req.Header.Set("User-Agent", bilibiliUA)
		req.Header.Set("Referer", "https://www.bilibili.com")
		req.Header.Set("Accept", "*/*")
	} else {
		req.Header.Set("User-Agent", browserUA)
	}
	var param *string
	if q := r.URL.Query(); q.Has("domand_bid") {
		v := q.Get("domand_bid")
		param = &v
	}
	if bid := nicoBid(param, raw); bid != nil && provider == "niconico" {
		req.Header.Set("Cookie", nicoBidCookie(clean, *bid))
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	ask := func() (*http.Response, error) { return s.proxyClient.Do(req) }
	var res *http.Response
	var err error
	if key == "" {
		res, err = ask()
	} else {
		var img keptImage
		var kept bool
		if img, kept, res, err = s.imageOrResponse(key, ask); kept {
			img.write(w)
			return
		}
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		httpx.Error(w, r, http.StatusUnprocessableEntity, "Proxy fetch failed", "error")
		return
	}
	defer res.Body.Close()
	ct := res.Header.Get("Content-Type")
	thumbFallback := res.StatusCode == http.StatusNotFound && hostIs(target.Hostname(), "ytimg.com") && strings.HasPrefix(ct, "image/")
	if res.StatusCode/100 != 2 && !thumbFallback {
		httpx.Error(w, r, http.StatusUnprocessableEntity, "Upstream returned "+strconv.Itoa(res.StatusCode), "error")
		return
	}
	status := res.StatusCode
	if thumbFallback {
		status = http.StatusOK
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	if strings.Contains(strings.ToLower(ct), "mpegurl") || strings.HasSuffix(strings.ToLower(target.Path), ".m3u8") {
		body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
		if err != nil {
			httpx.Error(w, r, http.StatusUnprocessableEntity, "Proxy fetch failed", "error")
			return
		}
		out := googlevideoURL.ReplaceAllStringFunc(string(body), func(m string) string { return "/proxy?url=" + url.QueryEscape(m) })
		h.Set("Content-Type", ct)
		if cc := res.Header.Get("Cache-Control"); cc != "" {
			h.Set("Cache-Control", cc)
		}
		w.WriteHeader(status)
		io.WriteString(w, out)
		return
	}
	h.Set("Content-Type", ct)
	for _, k := range []string{"Content-Range", "Accept-Ranges", "Cache-Control", "Content-Length"} {
		if v := res.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	w.WriteHeader(status)
	copyBody(w, res.Body)
}

func copyBody(w io.Writer, r io.Reader) {
	buf := copyBufs.Get().(*[]byte)
	io.CopyBuffer(w, r, *buf)
	copyBufs.Put(buf)
}

var maxAgeRe = regexp.MustCompile(`max-age=(\d+)`)

func maxAge(cc string) int64 {
	m := maxAgeRe.FindStringSubmatch(cc)
	if m == nil {
		return -1
	}
	n, _ := strconv.ParseInt(m[1], 10, 64)
	return n
}
