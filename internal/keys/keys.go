// Package keys generates, encodes and parses the service's two secret keys:
// the RSA key that signs access tokens and the HMAC key that tags refresh
// tokens and proof-of-work challenges. Encoding lives here so the setup
// command and the service always agree on the stored format.
package keys

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"gameservices/internal/tokens"
)

const (
	// SigningKeyBits is the size of generated RSA keys.
	SigningKeyBits = 2048
	// MACKeyBytes is the size of generated HMAC keys.
	MACKeyBytes = 32
)

// NewSigningKey generates an RSA signing key.
func NewSigningKey() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, SigningKeyBits)
}

// EncodeSigningKey returns the stored form: PKCS#8 PEM.
func EncodeSigningKey(key *rsa.PrivateKey) (string, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}

// ParseSigningKey reads the stored form and checks the key is RSA and large enough.
func ParseSigningKey(pemText string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("signing key: no PEM block")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("signing key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("signing key: not an RSA key")
	}
	if key.N.BitLen() < SigningKeyBits {
		return nil, fmt.Errorf("signing key: %d bits, need at least %d", key.N.BitLen(), SigningKeyBits)
	}
	return key, nil
}

// NewMACKey generates an HMAC key.
func NewMACKey() ([]byte, error) {
	b := make([]byte, MACKeyBytes)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// EncodeMACKey returns the stored form: standard base64.
func EncodeMACKey(key []byte) string {
	return base64.StdEncoding.EncodeToString(key)
}

// ParseMACKey reads the stored form and checks its length.
func ParseMACKey(text string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, fmt.Errorf("MAC key: %w", err)
	}
	if len(key) < tokens.MinMACKeyBytes {
		return nil, fmt.Errorf("MAC key: %d bytes, need at least %d", len(key), tokens.MinMACKeyBytes)
	}
	return key, nil
}

// Fingerprint identifies a public key without revealing anything secret:
// the first 16 hex digits of the SHA-256 of its PKIX encoding.
func Fingerprint(pub *rsa.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "unknown"
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:8])
}
