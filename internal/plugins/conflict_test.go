package plugins

import (
	"errors"
	"testing"
)

func TestSharedHost(t *testing.T) {
	cases := []struct {
		a, b []string
		want string
	}{
		{[]string{"videos.example.org"}, []string{"videos.example.org"}, "videos.example.org"},
		{[]string{"*.example.org"}, []string{"videos.example.org"}, "*.example.org"},
		{[]string{"videos.example.org"}, []string{"*.example.org"}, "videos.example.org"},
		{[]string{"*.example.org"}, []string{"*.videos.example.org"}, "*.example.org"},
		{[]string{"videos.example.org"}, []string{"example.org", "other.example.net"}, ""},
		{[]string{"tube.example"}, nil, ""},
	}
	for _, c := range cases {
		if got := sharedHost(c.a, c.b); got != c.want {
			t.Errorf("sharedHost(%v, %v) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

func TestCheckLinksNamesThePluginThatOwnsTheHost(t *testing.T) {
	m := &Manager{byID: map[string]*Plugin{}}
	mod := loadFixture(t, testRuntime(Limits{}), "good", map[string]any{"hosts": []any{"tube.example.org"}})
	m.byID[mod.ref.ID] = newPlugin(1000, mod, nil, quiet)
	var taken *HostTakenError
	err := m.checkLinks("org.example.other", Policy{URLs: mod.policy().URLs})
	if !errors.As(err, &taken) || taken.Plugin.ID != mod.ref.ID {
		t.Fatalf("checkLinks = %v, want the host taken by %s", err, mod.ref.ID)
	}
	if err := m.checkLinks(mod.ref.ID, mod.policy()); err != nil {
		t.Fatalf("a plugin never conflicts with itself: %v", err)
	}
	if err := m.checkLinks("org.example.other", Policy{URLs: []string{"elsewhere.example.net"}}); err != nil {
		t.Fatalf("distinct hosts: %v", err)
	}
}
