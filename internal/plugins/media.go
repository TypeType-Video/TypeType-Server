package plugins

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const mediaTTL = 12 * time.Hour

// signer makes the media links the server hands out for plugin streams: only a URL a plugin returned, signed by
// this server, goes through the plugin media proxy, so it never becomes an open proxy.
type signer struct{ key []byte }

func (s *signer) mac(payload string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Sign returns the token for raw, served by plugin id, valid for mediaTTL.
func (s *signer) Sign(id, raw string, now time.Time) string {
	return s.SignUntil(id, raw, now.Add(mediaTTL).Unix())
}

// SignUntil returns the token for raw that expires at exp, in Unix seconds.
func (s *signer) SignUntil(id, raw string, exp int64) string {
	payload := "pm1." + base64.RawURLEncoding.EncodeToString([]byte(id)) + "." +
		base64.RawURLEncoding.EncodeToString([]byte(raw)) + "." + strconv.FormatInt(exp, 10)
	return payload + "." + s.mac(payload)
}

// Verify returns the plugin id, URL and expiry of a token this server signed and that has not expired.
func (s *signer) Verify(token string, now time.Time) (id, raw string, exp int64, ok bool) {
	i := strings.LastIndexByte(token, '.')
	if i < 0 || len(s.key) == 0 {
		return "", "", 0, false
	}
	payload, mac := token[:i], token[i+1:]
	if !hmac.Equal([]byte(mac), []byte(s.mac(payload))) {
		return "", "", 0, false
	}
	parts := strings.Split(payload, ".")
	if len(parts) != 4 || parts[0] != "pm1" {
		return "", "", 0, false
	}
	exp, err := strconv.ParseInt(parts[3], 10, 64)
	idb, e1 := base64.RawURLEncoding.DecodeString(parts[1])
	rawb, e2 := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || e1 != nil || e2 != nil || now.Unix() > exp {
		return "", "", 0, false
	}
	return string(idb), string(rawb), exp, true
}

func (m *Manager) SignMedia(id, raw string) string { return m.media.Sign(id, raw, time.Now()) }

func (m *Manager) SignMediaUntil(id, raw string, exp int64) string {
	return m.media.SignUntil(id, raw, exp)
}

func (m *Manager) VerifyMedia(token string) (id, raw string, exp int64, ok bool) {
	return m.media.Verify(token, time.Now())
}

// PublicImage is where an image really is. The web shows images through the proxy of the instance, whose address a
// plugin has no reason to learn, and the links signed for a service plugin only open on the instance: those give
// nothing.
func PublicImage(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && (strings.HasSuffix(u.Path, "/proxy") || strings.HasSuffix(u.Path, "/proxy/image")) {
		u, err = url.Parse(u.Query().Get("url"))
	}
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || strings.Contains(u.Path, "/plugins/media/") {
		return ""
	}
	return u.String()
}
