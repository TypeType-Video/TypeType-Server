package plugins

import (
	"strings"
	"testing"
)

func TestManifestValidation(t *testing.T) {
	good := func() Manifest {
		return Manifest{ID: "dev.example.peertube", Version: "1.2.0", API: API, Name: "PeerTube", License: "GPL-3.0-only",
			Capabilities: []string{FnSearch, FnVideo}, Network: Network{Fetch: []string{"setting:instances"}, Media: []string{"*"}, URLs: []string{"setting:instances"}},
			Settings: []Setting{{Key: "instances", Label: "Instances", Type: SettingList}}}
	}
	m := good()
	if err := m.Validate(); err != nil {
		t.Fatalf("good manifest: %v", err)
	}
	cases := map[string]func(*Manifest){
		"id:":                func(m *Manifest) { m.ID = "PeerTube" },
		"version:":           func(m *Manifest) { m.Version = "1.2" },
		"api:":               func(m *Manifest) { m.API = API + 1 },
		"capabilities[0]:":   func(m *Manifest) { m.Capabilities = []string{"upload"} },
		"network.fetch[0]:":  func(m *Manifest) { m.Network.Fetch = []string{"*"} },
		"network.urls[0]:":   func(m *Manifest) { m.Network.URLs = []string{"setting:missing"} },
		"tests[0].function:": func(m *Manifest) { m.Tests = []Test{{Function: FnComments}} },
		"settings[0].type:":  func(m *Manifest) { m.Settings[0].Type = "number" },
	}
	for want, change := range cases {
		m := good()
		change(&m)
		if err := m.Validate(); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Fatalf("%s: got %v", want, err)
		}
	}
}

func TestAccountManifestValidation(t *testing.T) {
	good := func() Manifest {
		return Manifest{ID: "dev.example.presence", Version: "1.0.0", API: API, Name: "Presence", License: "MIT",
			Capabilities: []string{FnPlayback}, Network: Network{Fetch: []string{"api.example.org"}, Sockets: []string{"gateway.example.org"}},
			Account: &Account{Settings: []Setting{{Key: "token", Label: "Token", Type: SettingSecret}, {Key: "show_title", Label: "Show title", Type: SettingBool}}}}
	}
	m := good()
	if err := m.Validate(); err != nil {
		t.Fatalf("an account plugin needs no links: %v", err)
	}
	if m.IsService() || !m.ForAccounts() {
		t.Fatal("a playback-only plugin is not a service")
	}
	cases := map[string]func(*Manifest){
		"account.settings[0].type:":    func(m *Manifest) { m.Account.Settings[0].Type = SettingList },
		"account.settings[0].default:": func(m *Manifest) { m.Account.Settings[0].Default = "abc" },
		"account.settings[1].key:":     func(m *Manifest) { m.Account.Settings[1].Key = "token" },
		"account:": func(m *Manifest) {
			m.Capabilities, m.Network.Sockets, m.Network.URLs = []string{FnSearch}, nil, []string{"videos.example.org"}
		},
		"network.sockets:": func(m *Manifest) {
			m.Capabilities, m.Account, m.Network.URLs = []string{FnSearch}, nil, []string{"videos.example.org"}
		},
		"network.sockets[0]:": func(m *Manifest) { m.Network.Sockets = []string{"*"} },
		"network.local[0]:":   func(m *Manifest) { m.Network.Local = []string{"10.0.0.5:8000"} },
		"network.local:": func(m *Manifest) {
			m.Capabilities, m.Account, m.Network.Sockets, m.Network.URLs = []string{FnSearch}, nil, nil, []string{"videos.example.org"}
			m.Settings, m.Network.Local = []Setting{{Key: "at", Label: "At", Type: SettingList}}, []string{"setting:at"}
		},
		"network.urls:": func(m *Manifest) { m.Capabilities = append(m.Capabilities, FnSearch) },
	}
	for want, change := range cases {
		m := good()
		change(&m)
		if err := m.Validate(); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Fatalf("%s: got %v", want, err)
		}
	}
	admin := good()
	admin.Settings = []Setting{{Key: "key", Label: "Key", Type: SettingSecret}}
	if err := admin.Validate(); err == nil || !strings.HasPrefix(err.Error(), "settings[0].type:") {
		t.Fatalf("a secret belongs to a user, never to the admin settings: %v", err)
	}
}

func TestAccountPolicyAsksTheAdminAgain(t *testing.T) {
	m := Manifest{Capabilities: []string{FnPlayback}, Network: Network{Sockets: []string{"gateway.example.org"}}}
	p := resolvePolicy(&m, nil)
	if !p.Playback || !p.AllowsSocket("gateway.example.org") || p.AllowsSocket("other.example.org") {
		t.Fatalf("policy %+v", p)
	}
	if (Policy{}).Covers(p) || (Policy{Playback: true}).Covers(p) || (Policy{Sockets: p.Sockets}).Covers(p) {
		t.Fatal("playback and sockets each need the admin")
	}
	if more := (Policy{Sockets: p.Sockets, Playback: true, History: true}); p.Covers(more) || !more.Covers(p) {
		t.Fatal("the history needs the admin too")
	}
	if !p.Covers(Policy{Sockets: p.Sockets}) {
		t.Fatal("the approved policy covers itself")
	}
}
