package plugins

import (
	"errors"
	"strings"
	"testing"
)

const testSecretKey = "0123456789abcdef0123456789abcdef"

func TestVaultSealsForOnePluginAndOneUser(t *testing.T) {
	v := newVault(testSecretKey, []byte("ids"))
	sealed, err := v.seal("dev.example.a", "user-1", map[string]string{"token": "witness-secret-value"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, "witness-secret-value") || !strings.HasPrefix(sealed, "gcm256.") {
		t.Fatalf("sealed value shows the secret: %s", sealed)
	}
	got, err := v.open("dev.example.a", "user-1", sealed)
	if err != nil || got["token"] != "witness-secret-value" {
		t.Fatalf("open: %v %v", got, err)
	}
	for _, other := range [][2]string{{"dev.example.b", "user-1"}, {"dev.example.a", "user-2"}} {
		if _, err := v.open(other[0], other[1], sealed); err == nil {
			t.Fatalf("a sealed row opened for %v", other)
		}
	}
	if _, err := newVault("another-key-of-at-least-32-chars!!", nil).open("dev.example.a", "user-1", sealed); err == nil {
		t.Fatal("a sealed row opened with another key")
	}
}

func TestVaultWithoutKeyStoresNoSecret(t *testing.T) {
	v := newVault("short", nil)
	if _, err := v.seal("dev.example.a", "u", map[string]string{"token": "x"}); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("got %v", err)
	}
	if s, err := v.seal("dev.example.a", "u", nil); err != nil || s != "" {
		t.Fatalf("no secret needs no key: %q %v", s, err)
	}
}

func TestAccountIDIsOpaqueAndPerPlugin(t *testing.T) {
	v := newVault("", []byte("ids"))
	a, b := v.accountID("dev.example.a", "user-1"), v.accountID("dev.example.b", "user-1")
	if a == b || a != v.accountID("dev.example.a", "user-1") || strings.Contains(a, "user-1") {
		t.Fatalf("ids %q %q", a, b)
	}
}
