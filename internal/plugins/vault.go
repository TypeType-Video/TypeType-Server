package plugins

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// ErrNoSecretKey refuses to store a secret while the server has no key to encrypt it with.
var ErrNoSecretKey = errors.New("PLUGIN_SECRET_ENCRYPTION_KEY is not set on this server")

// vault encrypts what users give account plugins and names users to plugins. The key comes from the server
// configuration, never from the database, so a copy of the database alone reads no secret.
type vault struct {
	aead  cipher.AEAD
	idKey []byte
}

func newVault(secret string, idKey []byte) *vault {
	v := &vault{idKey: idKey}
	if len(secret) >= 32 {
		key := sha256.Sum256([]byte(secret))
		block, _ := aes.NewCipher(key[:])
		v.aead, _ = cipher.NewGCM(block)
	}
	return v
}

func (v *vault) canSeal() bool { return v.aead != nil }

// aad binds a sealed value to one plugin and one user: a row copied to another user or plugin does not open.
func aad(plugin, user string) []byte {
	return []byte("typetype.plugin-secret\x00" + plugin + "\x00" + user)
}

func (v *vault) seal(plugin, user string, secrets map[string]string) (string, error) {
	if len(secrets) == 0 {
		return "", nil
	}
	if !v.canSeal() {
		return "", ErrNoSecretKey
	}
	plain, _ := json.Marshal(secrets)
	nonce := make([]byte, 12)
	rand.Read(nonce)
	return "gcm256." + base64.RawURLEncoding.EncodeToString(v.aead.Seal(nonce, nonce, plain, aad(plugin, user))), nil
}

func (v *vault) open(plugin, user, sealed string) (map[string]string, error) {
	out := map[string]string{}
	if sealed == "" {
		return out, nil
	}
	if !v.canSeal() {
		return nil, ErrNoSecretKey
	}
	raw, ok := strings.CutPrefix(sealed, "gcm256.")
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if !ok || err != nil || len(b) <= 12 {
		return nil, errors.New("sealed plugin secrets are malformed")
	}
	plain, err := v.aead.Open(nil, b[:12], b[12:], aad(plugin, user))
	if err != nil {
		return nil, errors.New("sealed plugin secrets do not open with this key")
	}
	return out, json.Unmarshal(plain, &out)
}

// accountID is how a plugin knows a user: stable for that plugin, different for every other plugin, and not
// reversible to the user id.
func (v *vault) accountID(plugin, user string) string { return v.opaque(plugin + "\x00" + user) }

// sessionID names a player for one plugin, from a random run that says nothing of the user or the device.
func (v *vault) sessionID(plugin, run string) string {
	return v.opaque("session\x00" + plugin + "\x00" + run)
}

func (v *vault) opaque(name string) string {
	mac := hmac.New(sha256.New, v.idKey)
	mac.Write([]byte(name))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:18])
}
