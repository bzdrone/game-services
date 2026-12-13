package tokens

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strconv"
	"time"
)

const linkNoncePurpose = "link-nonce-v1"

// ErrInvalidLinkNonce means a link nonce is malformed, expired, or was issued
// to another player.
var ErrInvalidLinkNonce = errors.New("tokens: invalid link nonce")

// NewLinkNonce returns a nonce for linking an account to playerID, valid until
// expires: "<expiry>.<random>.<tag>". The tag covers the player ID, but the
// nonce does not contain it, so the identity provider never sees the player
// ID. The server stores nothing.
func NewLinkNonce(mac *MAC, playerID string, expires time.Time) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	expS := strconv.FormatInt(expires.Unix(), 10)
	rnd := base64.RawURLEncoding.EncodeToString(raw)
	return joinParts(expS, rnd, mac.Tag(linkNoncePurpose, playerID, expS, rnd)), nil
}

// CheckLinkNonce checks that nonce was issued to playerID and has not expired
// at now. It does no storage access.
func CheckLinkNonce(mac *MAC, nonce, playerID string, now time.Time) error {
	if len(nonce) > 128 {
		return ErrInvalidLinkNonce
	}
	parts, ok := splitParts(nonce, 3)
	if !ok || !mac.HasValidTag(parts[2], linkNoncePurpose, playerID, parts[0], parts[1]) {
		return ErrInvalidLinkNonce
	}
	exp, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || now.Unix() > exp {
		return ErrInvalidLinkNonce
	}
	return nil
}
