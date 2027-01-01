package plugins

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	idRe     = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*){2,}$`)
	semverRe = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?$`)
	hostRe   = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,63}$`)
	keyRe    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

const (
	maxNameLen        = 60
	maxDescriptionLen = 500
	maxHosts          = 64
	maxSettings       = 16
	maxAccountFields  = 8
	maxTests          = 8
)

// Validate checks a manifest the way the index CI and the server both do; the error names the field at fault.
func (m *Manifest) Validate() error {
	switch {
	case !idRe.MatchString(m.ID) || len(m.ID) > 100:
		return fmt.Errorf("id: %q is not a reverse domain name like dev.example.peertube", m.ID)
	case !semverRe.MatchString(m.Version):
		return fmt.Errorf("version: %q is not a semantic version", m.Version)
	case m.API != API && m.API != API-1 || m.API < 1:
		return fmt.Errorf("api: %d is not supported, this server speaks %d", m.API, API)
	case strings.TrimSpace(m.Name) == "" || len(m.Name) > maxNameLen:
		return fmt.Errorf("name: required, at most %d characters", maxNameLen)
	case len(m.Description) > maxDescriptionLen:
		return fmt.Errorf("description: at most %d characters", maxDescriptionLen)
	case strings.TrimSpace(m.License) == "":
		return fmt.Errorf("license: required, an SPDX identifier")
	case len(m.Capabilities) == 0:
		return fmt.Errorf("capabilities: at least one of %s", strings.Join(Capabilities, ", "))
	}
	for i, c := range m.Capabilities {
		if !slices.Contains(Capabilities, c) {
			return fmt.Errorf("capabilities[%d]: %q is unknown", i, c)
		}
	}
	if m.Homepage != "" && !strings.HasPrefix(m.Homepage, "https://") {
		return fmt.Errorf("homepage: https required")
	}
	if err := validateSettings("settings", m.Settings, maxSettings, SettingString, SettingList, SettingBool); err != nil {
		return err
	}
	if err := m.validateAccount(); err != nil {
		return err
	}
	for name, hosts := range map[string][]string{"fetch": m.Network.Fetch, "media": m.Network.Media, "urls": m.Network.URLs,
		"sockets": m.Network.Sockets, "local": m.Network.Local} {
		if err := m.validateHosts(name, hosts); err != nil {
			return err
		}
	}
	if len(m.Network.URLs) == 0 && m.IsService() {
		return fmt.Errorf("network.urls: at least one host, so links can be routed to the plugin")
	}
	if len(m.Tests) > maxTests {
		return fmt.Errorf("tests: at most %d", maxTests)
	}
	for i, t := range m.Tests {
		if t.Function != FnInfo && !m.Has(t.Function) {
			return fmt.Errorf("tests[%d].function: %q is not a declared capability", i, t.Function)
		}
	}
	return nil
}

func validateSettings(field string, settings []Setting, limit int, types ...string) error {
	if len(settings) > limit {
		return fmt.Errorf("%s: at most %d", field, limit)
	}
	seen := map[string]bool{}
	for i, s := range settings {
		switch {
		case !keyRe.MatchString(s.Key) || seen[s.Key]:
			return fmt.Errorf("%s[%d].key: %q must be unique, lowercase, letters, digits and _", field, i, s.Key)
		case strings.TrimSpace(s.Label) == "" || len(s.Label) > maxNameLen:
			return fmt.Errorf("%s[%d].label: required, at most %d characters", field, i, maxNameLen)
		case len(s.Description) > maxDescriptionLen:
			return fmt.Errorf("%s[%d].description: at most %d characters", field, i, maxDescriptionLen)
		case !slices.Contains(types, s.Type):
			return fmt.Errorf("%s[%d].type: one of %s", field, i, strings.Join(types, ", "))
		case s.Type == SettingSecret && s.Default != nil:
			return fmt.Errorf("%s[%d].default: a secret has no default", field, i)
		}
		seen[s.Key] = true
	}
	return nil
}

// validateAccount keeps everything that acts for one user behind a capability that runs for one user: account
// settings and sockets only make sense when the server calls the plugin for a user who turned it on.
func (m *Manifest) validateAccount() error {
	if !m.ForAccounts() {
		switch {
		case m.Account != nil:
			return fmt.Errorf("account: only a plugin with the %s or %s capability runs for a user", FnPlayback, FnAudio)
		case len(m.Network.Sockets) > 0:
			return fmt.Errorf("network.sockets: only a plugin with the %s capability may open sockets", FnPlayback)
		case len(m.Network.Local) > 0:
			return fmt.Errorf("network.local: only a plugin with the %s or %s capability may reach a local address", FnPlayback, FnAudio)
		}
		return nil
	}
	if len(m.Network.Sockets) > 0 && !m.Has(FnPlayback) {
		return fmt.Errorf("network.sockets: only a plugin with the %s capability may open sockets", FnPlayback)
	}
	if m.Has(FnAudio) && len(m.Network.Local) == 0 {
		return fmt.Errorf("network.local: a plugin with the %s capability needs the address the sound goes to", FnAudio)
	}
	if m.Account == nil {
		return nil
	}
	if m.Account.History && !m.Has(FnPlayback) {
		return fmt.Errorf("account.history: only a plugin with the %s capability reads the history", FnPlayback)
	}
	return validateSettings("account.settings", m.Account.Settings, maxAccountFields, SettingString, SettingBool, SettingSecret)
}

func (m *Manifest) validateHosts(name string, hosts []string) error {
	if len(hosts) > maxHosts {
		return fmt.Errorf("network.%s: at most %d entries", name, maxHosts)
	}
	for i, h := range hosts {
		if key, ok := strings.CutPrefix(h, "setting:"); ok {
			if s := m.setting(key); s == nil || s.Type != SettingList {
				return fmt.Errorf("network.%s[%d]: %q names no list setting", name, i, h)
			}
			continue
		}
		if name == "local" {
			return fmt.Errorf("network.local[%d]: %q must be setting:<key>, the admin gives the address", i, h)
		}
		if h == "*" && name == "media" {
			continue
		}
		if !hostRe.MatchString(h) {
			return fmt.Errorf("network.%s[%d]: %q is not a host name or *.domain wildcard", name, i, h)
		}
	}
	return nil
}

func (m *Manifest) setting(key string) *Setting {
	for i := range m.Settings {
		if m.Settings[i].Key == key {
			return &m.Settings[i]
		}
	}
	return nil
}

func (m *Manifest) Has(capability string) bool { return slices.Contains(m.Capabilities, capability) }

// IsService says whether the plugin adds a service: only then does it show in the service picker and own links.
func (m *Manifest) IsService() bool {
	return slices.ContainsFunc(m.Capabilities, func(c string) bool { return slices.Contains(serviceCapabilities, c) })
}

// ForAccounts says whether the server calls the plugin for users who turn it on for themselves.
func (m *Manifest) ForAccounts() bool { return m.Has(FnPlayback) || m.Has(FnAudio) }

// AccountSettings lists what a user fills in to turn the plugin on, secrets included.
func (m *Manifest) AccountSettings() []Setting {
	if m.Account == nil {
		return nil
	}
	return m.Account.Settings
}

func (m *Manifest) Ref() Ref { return Ref{ID: m.ID, Name: m.Name, Version: m.Version} }
