package plugins

import (
	"strings"
	"testing"
	"time"
)

func TestSignerRefusesTamperedAndExpiredLinks(t *testing.T) {
	s := &signer{key: []byte("k")}
	now := time.Unix(1_800_000_000, 0)
	tok := s.Sign("dev.example.peertube", "https://cdn.example.org/v/", now)
	if id, raw, _, ok := s.Verify(tok, now); !ok || id != "dev.example.peertube" || raw != "https://cdn.example.org/v/" {
		t.Fatalf("verify = %q %q %v", id, raw, ok)
	}
	if _, _, _, ok := s.Verify(tok, now.Add(mediaTTL+time.Second)); ok {
		t.Fatal("expired link accepted")
	}
	parts := strings.Split(tok, ".")
	parts[2] = "aHR0cHM6Ly9ldmlsLmV4YW1wbGUubmV0Lw"
	if _, _, _, ok := s.Verify(strings.Join(parts, "."), now); ok {
		t.Fatal("tampered link accepted")
	}
	if _, _, _, ok := (&signer{key: []byte("other")}).Verify(tok, now); ok {
		t.Fatal("link signed by another key accepted")
	}
}
