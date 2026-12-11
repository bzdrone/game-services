package tokens

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"
)

const refreshPurpose = "refresh-token-v1"

// ErrInvalidRefreshToken means a refresh token is malformed or its tag is wrong.
var ErrInvalidRefreshToken = errors.New("tokens: invalid refresh token")

// RefreshToken is a parsed refresh token: <player ID>.<token ID>.<secret>.<tag>.
type RefreshToken struct {
	PlayerID string
	TokenID  string
	Secret   string
}

// NewRefreshToken creates a refresh token for playerID and tokenID. It returns
// the token to give the client and the secret hash to store.
func NewRefreshToken(mac *MAC, playerID, tokenID string) (token, secretHash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)
	tag := mac.Tag(refreshPurpose, playerID, tokenID, secret)
	return joinParts(playerID, tokenID, secret, tag), HashSecret(secret), nil
}

// ParseRefreshToken checks the token's format and tag without any storage
// access, so forged tokens are rejected before the database is read.
func ParseRefreshToken(mac *MAC, token string) (RefreshToken, error) {
	if len(token) > 256 {
		return RefreshToken{}, ErrInvalidRefreshToken
	}
	parts, ok := splitParts(token, 4)
	if !ok || !strings.HasPrefix(parts[0], "p_") || !strings.HasPrefix(parts[1], "r_") {
		return RefreshToken{}, ErrInvalidRefreshToken
	}
	if !mac.HasValidTag(parts[3], refreshPurpose, parts[0], parts[1], parts[2]) {
		return RefreshToken{}, ErrInvalidRefreshToken
	}
	return RefreshToken{PlayerID: parts[0], TokenID: parts[1], Secret: parts[2]}, nil
}

// HashSecret returns the stored form of a refresh token secret. The secret is
// 256 random bits, so a fast hash is enough.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// IsSecretMatch compares a presented secret with a stored hash in constant time.
func IsSecretMatch(secret, storedHash string) bool {
	return subtle.ConstantTimeCompare([]byte(HashSecret(secret)), []byte(storedHash)) == 1
}
