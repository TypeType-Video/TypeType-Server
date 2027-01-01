package plugins

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var localHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9_.-]*[a-z0-9])?$`)

// localAddresses reads the addresses the admin gave for network.local, each an exact "host:port".
func localAddresses(m *Manifest, settings map[string]any) []string {
	var out []string
	for _, h := range m.Network.Local {
		key, _ := strings.CutPrefix(h, "setting:")
		for _, v := range settingList(settings, m, key) {
			if a := localAddress(v); a != "" {
				out = append(out, a)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// localAddress takes "host:port" from a setting value that may also be written as a URL.
func localAddress(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "http" || u.User != nil {
		return ""
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 || net.ParseIP(host) == nil && !localHostRe.MatchString(host) {
		return ""
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// AllowsLocal says whether the admin approved this exact address inside the server's network.
func (p Policy) AllowsLocal(hostport string) bool {
	return p.Grants(PermLocal) && slices.Contains(p.Local, strings.ToLower(hostport))
}
