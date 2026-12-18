package api

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"typetype.dev/server/internal/httpx"
	"typetype.dev/server/internal/netguard"
)

const maxPluginManifest = 2 << 20

var (
	pluginURIAttr = regexp.MustCompile(`URI="([^"]+)"`)
	pluginAbsURL  = regexp.MustCompile(`https://[^\s"'<>]+`)
	keptHeaders   = []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag", "Last-Modified"}
)

func newPluginMediaClient(proxy string) *http.Client {
	t := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: netguard.PublicOnly}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	if u, err := url.Parse(proxy); err == nil && proxy != "" {
		t.Proxy = http.ProxyURL(u)
		t.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// mediaLink signs the directory of raw, so relative URIs inside a playlist or manifest resolve under the same link.
func (s *Server) mediaLink(id, raw string) string {
	return mediaLinkWith(raw, func(base string) string { return s.plugins.SignMedia(id, base) })
}

// mediaLinkUntil signs like mediaLink with the expiry of the link being answered. A live playlist is fetched again
// every few seconds, and hls.js drops it when a segment it already has comes back under another URL.
func (s *Server) mediaLinkUntil(id, raw string, exp int64) string {
	return mediaLinkWith(raw, func(base string) string { return s.plugins.SignMediaUntil(id, base, exp) })
}

func mediaLinkWith(raw string, sign func(base string) string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return ""
	}
	dir, file := path.Split(u.EscapedPath())
	tail := file
	if u.RawQuery != "" {
		tail += "?" + u.RawQuery
	}
	return "/plugins/media/" + sign("https://"+u.Host+dir) + "/" + tail
}

// relativeMediaLink turns a media link into one relative to the media URL being answered, rest being its part
// after the token. Clients reach the API under their own prefix (the web uses /api), so a path from the root would
// leave it; a relative one resolves under whatever prefix fetched the playlist.
func relativeMediaLink(rest, link string) string {
	return strings.Repeat("../", 1+strings.Count(rest, "/")) + strings.TrimPrefix(link, "/plugins/media/")
}

func (s *Server) pluginMediaRoutes(rt *Router) {
	rt.Handle("GET", "/plugins/media/{token}/{rest...}", s.zones.proxy.Limit(nil, s.pluginMedia))
	rt.Handle("HEAD", "/plugins/media/{token}/{rest...}", s.zones.proxy.Limit(nil, s.pluginMedia))
}

func (s *Server) pluginMedia(w http.ResponseWriter, r *http.Request) {
	id, base, exp, ok := s.plugins.VerifyMedia(r.PathValue("token"))
	if !ok {
		httpx.Error(w, r, http.StatusForbidden, "media_link_invalid", "media_link_invalid")
		return
	}
	p := s.plugins.ByID(id)
	if p == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "plugin_disabled", "plugin_disabled")
		return
	}
	b, err := url.Parse(base)
	if err != nil {
		httpx.Error(w, r, http.StatusForbidden, "media_link_invalid", "media_link_invalid")
		return
	}
	target, err := b.Parse(r.PathValue("rest"))
	if err == nil {
		target.RawQuery = r.URL.RawQuery
	}
	if err != nil || target.Scheme != "https" || target.Host != b.Host || !p.Policy().AllowsMedia(target.Hostname()) {
		httpx.Error(w, r, http.StatusForbidden, "media_host_not_allowed", "media_host_not_allowed")
		return
	}
	req, _ := http.NewRequestWithContext(r.Context(), r.Method, target.String(), nil)
	req.Header.Set("User-Agent", "TypeType-Plugin/1")
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	res, err := s.pluginHTTP.Do(req)
	if err != nil {
		code := "upstream_unavailable"
		if errors.Is(err, netguard.ErrNonPublic) {
			code = "media_host_not_allowed"
		}
		httpx.Error(w, r, http.StatusBadGateway, code, code)
		return
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		if loc, err := target.Parse(res.Header.Get("Location")); err == nil && loc.Scheme == "https" && p.Policy().AllowsMedia(loc.Hostname()) {
			w.Header().Set("Location", relativeMediaLink(r.PathValue("rest"), s.mediaLinkUntil(id, loc.String(), exp)))
			w.WriteHeader(http.StatusFound)
			return
		}
		httpx.Error(w, r, http.StatusForbidden, "media_host_not_allowed", "media_host_not_allowed")
		return
	}
	ct := res.Header.Get("Content-Type")
	if kind := manifestKind(ct, target.Path); kind != "" && res.StatusCode == http.StatusOK && r.Method == http.MethodGet {
		body, err := io.ReadAll(io.LimitReader(res.Body, maxPluginManifest))
		if err != nil {
			httpx.Error(w, r, http.StatusBadGateway, "upstream_unavailable", "upstream_unavailable")
			return
		}
		out := s.rewriteManifest(id, exp, kind, r.PathValue("rest"), string(body))
		w.Header().Set("Content-Type", ct)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, out)
		return
	}
	for _, h := range keptHeaders {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.WriteHeader(res.StatusCode)
	if r.Method == http.MethodGet {
		copyBody(w, res.Body)
	}
}

func manifestKind(ct, p string) string {
	ct, p = strings.ToLower(ct), strings.ToLower(p)
	switch {
	case strings.Contains(ct, "mpegurl") || strings.HasSuffix(p, ".m3u8"):
		return "hls"
	case strings.Contains(ct, "dash+xml") || strings.HasSuffix(p, ".mpd"):
		return "dash"
	}
	return ""
}

// rewriteManifest sends every absolute URI of a playlist or manifest through the media proxy; relative ones already
// resolve under the signed link. A host the plugin may not use is still rewritten, and the proxy refuses it.
func (s *Server) rewriteManifest(id string, exp int64, kind, rest, body string) string {
	link := func(u string) string {
		if l := s.mediaLinkUntil(id, u, exp); l != "" {
			return relativeMediaLink(rest, l)
		}
		return u
	}
	if kind == "dash" {
		return pluginAbsURL.ReplaceAllStringFunc(body, func(u string) string {
			if strings.HasPrefix(u, "https://www.w3.org/") || strings.Contains(u, "urn:") {
				return u
			}
			return strings.ReplaceAll(link(strings.ReplaceAll(u, "&amp;", "&")), "&", "&amp;")
		})
	}
	lines := strings.Split(body, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "#"):
			lines[i] = pluginURIAttr.ReplaceAllStringFunc(line, func(m string) string {
				u := pluginURIAttr.FindStringSubmatch(m)[1]
				if strings.HasPrefix(u, "https://") {
					return `URI="` + link(u) + `"`
				}
				return m
			})
		case strings.HasPrefix(t, "https://"):
			lines[i] = link(t)
		case strings.HasPrefix(t, "http://"):
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}
