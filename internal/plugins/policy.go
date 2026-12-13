package plugins

import (
	"net/url"
	"slices"
	"strings"
)

// Policy is a manifest's network lists with the admin settings applied: the hosts as the admin approved them.
// Playback is the admin's leave for the plugin to receive what users who turn it on play; Sockets are the hosts it
// may then hold WebSockets open to for them.
type Policy struct {
	Fetch    []string `json:"fetch"`
	Media    []string `json:"media"`
	URLs     []string `json:"urls"`
	AnyMedia bool     `json:"anyMedia"`
	Sockets  []string `json:"sockets,omitempty"`
	Playback bool     `json:"playback,omitempty"`
}

func resolvePolicy(m *Manifest, settings map[string]any) Policy {
	expand := func(list []string) []string {
		out := []string{}
		for _, h := range list {
			if key, ok := strings.CutPrefix(h, "setting:"); ok {
				for _, v := range settingList(settings, m, key) {
					if host := hostOf(v); host != "" {
						out = append(out, host)
					}
				}
				continue
			}
			out = append(out, h)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	p := Policy{Fetch: expand(m.Network.Fetch), URLs: expand(m.Network.URLs), Playback: m.Has(FnPlayback)}
	if len(m.Network.Sockets) > 0 {
		p.Sockets = expand(m.Network.Sockets)
	}
	for _, h := range m.Network.Media {
		if h == "*" {
			p.AnyMedia = true
		}
	}
	p.Media = expand(slices.DeleteFunc(slices.Clone(m.Network.Media), func(h string) bool { return h == "*" }))
	return p
}

// Covers says whether every host of q is already approved in p: an update that needs more asks the admin again.
func (p Policy) Covers(q Policy) bool {
	for _, pair := range [][2][]string{{p.Fetch, q.Fetch}, {p.Media, q.Media}, {p.URLs, q.URLs}, {p.Sockets, q.Sockets}} {
		for _, h := range pair[1] {
			if !slices.Contains(pair[0], h) {
				return false
			}
		}
	}
	return (p.AnyMedia || !q.AnyMedia) && (p.Playback || !q.Playback)
}

func settingList(settings map[string]any, m *Manifest, key string) []string {
	v, ok := settings[key]
	if !ok {
		if s := m.setting(key); s != nil {
			v = s.Default
		}
	}
	items, _ := v.([]any)
	out := []string{}
	for _, it := range items {
		if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	if list, ok := v.([]string); ok {
		out = append(out, list...)
	}
	return out
}

// hostOf takes a host from a setting value, which may be a bare host or a URL.
func hostOf(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if strings.Contains(v, "://") {
		u, err := url.Parse(v)
		if err != nil {
			return ""
		}
		v = u.Hostname()
	}
	v = strings.TrimSuffix(v, ".")
	if !hostRe.MatchString(v) || strings.HasPrefix(v, "*.") {
		return ""
	}
	return v
}

func matchHost(list []string, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, h := range list {
		if h == host {
			return true
		}
		if suffix, ok := strings.CutPrefix(h, "*"); ok && strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func (p Policy) AllowsFetch(host string) bool { return matchHost(p.Fetch, host) }

func (p Policy) AllowsSocket(host string) bool { return matchHost(p.Sockets, host) }

func (p Policy) AllowsMedia(host string) bool {
	return p.AnyMedia || matchHost(p.Media, host) || matchHost(p.Fetch, host)
}

func (p Policy) OwnsURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" {
		return false
	}
	return matchHost(p.URLs, u.Hostname())
}
