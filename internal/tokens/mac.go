// Package tokens signs and checks the service's access tokens, refresh
// tokens and message authentication tags.
package tokens

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

// MinMACKeyBytes is the smallest accepted HMAC key.
const MinMACKeyBytes = 32

// MAC computes HMAC-SHA256 tags with a purpose label, so a tag made for one
// kind of value can never be accepted for another.
type MAC struct {
	key []byte
}

// NewMAC returns a MAC using key, which must be at least MinMACKeyBytes long.
func NewMAC(key []byte) (*MAC, error) {
	if len(key) < MinMACKeyBytes {
		return nil, errors.New("tokens: HMAC key too short")
	}
	k := make([]byte, len(key))
	copy(k, key)
	return &MAC{key: k}, nil
}

// Tag returns the base64url tag for purpose and parts.
func (m *MAC) Tag(purpose string, parts ...string) string {
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(purpose))
	for _, p := range parts {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

// HasValidTag reports whether tag matches purpose and parts, in constant time.
func (m *MAC) HasValidTag(tag, purpose string, parts ...string) bool {
	want := m.Tag(purpose, parts...)
	return hmac.Equal([]byte(tag), []byte(want))
}

// joinParts and splitParts keep the dotted token format in one place.
func joinParts(parts ...string) string { return strings.Join(parts, ".") }

func splitParts(s string, n int) ([]string, bool) {
	parts := strings.Split(s, ".")
	if len(parts) != n {
		return nil, false
	}
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
	}
	return parts, true
}
