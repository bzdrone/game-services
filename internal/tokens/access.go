package tokens

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Audience is the access token audience for every Game Services API.
const Audience = "game-services"

// ErrInvalidAccessToken means an access token failed verification.
var ErrInvalidAccessToken = errors.New("tokens: invalid access token")

// Signer issues RS256 access tokens. RSA is used because API Gateway's JWT
// authorizer for HTTP APIs accepts only RSA signatures.
type Signer struct {
	key    *rsa.PrivateKey
	keyID  string
	issuer string
	ttl    time.Duration
	now    func() time.Time
}

// NewSigner returns a Signer. now may be nil to use the system clock.
func NewSigner(key *rsa.PrivateKey, keyID, issuer string, ttl time.Duration, now func() time.Time) (*Signer, error) {
	if key == nil || key.N.BitLen() < 2048 {
		return nil, errors.New("tokens: RSA key must be at least 2048 bits")
	}
	if keyID == "" || issuer == "" || ttl <= 0 {
		return nil, errors.New("tokens: key ID, issuer and lifetime are required")
	}
	if now == nil {
		now = time.Now
	}
	return &Signer{key: key, keyID: keyID, issuer: issuer, ttl: ttl, now: now}, nil
}

// SignAccessToken returns an access token for playerID and its expiry time.
func (s *Signer) SignAccessToken(playerID string) (string, time.Time, error) {
	now := s.now()
	exp := now.Add(s.ttl)
	claims := jwt.RegisteredClaims{
		Issuer:    s.issuer,
		Subject:   playerID,
		Audience:  jwt.ClaimStrings{Audience},
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(exp),
	}
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	t.Header["kid"] = s.keyID
	signed, err := t.SignedString(s.key)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, exp, nil
}

// Verifier checks access tokens against a set of public keys by key ID.
type Verifier struct {
	keys   map[string]*rsa.PublicKey
	issuer string
	now    func() time.Time
}

// NewVerifier returns a Verifier. now may be nil to use the system clock.
func NewVerifier(keys map[string]*rsa.PublicKey, issuer string, now func() time.Time) *Verifier {
	if now == nil {
		now = time.Now
	}
	return &Verifier{keys: keys, issuer: issuer, now: now}
}

// VerifyAccessToken returns the player ID of a valid access token.
func (v *Verifier) VerifyAccessToken(token string) (string, error) {
	if len(token) > 4096 {
		return "", ErrInvalidAccessToken
	}
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(token, &claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		key, ok := v.keys[kid]
		if !ok {
			return nil, fmt.Errorf("unknown key ID %q", kid)
		}
		return key, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(Audience),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(v.now),
	)
	if err != nil || claims.Subject == "" {
		return "", ErrInvalidAccessToken
	}
	return claims.Subject, nil
}

// JWKS returns the JSON Web Key Set document for the given public keys.
func JWKS(keys map[string]*rsa.PublicKey) ([]byte, error) {
	type jwk struct {
		Kty string `json:"kty"`
		Use string `json:"use"`
		Alg string `json:"alg"`
		Kid string `json:"kid"`
		N   string `json:"n"`
		E   string `json:"e"`
	}
	set := struct {
		Keys []jwk `json:"keys"`
	}{Keys: []jwk{}}
	for kid, k := range keys {
		set.Keys = append(set.Keys, jwk{
			Kty: "RSA",
			Use: "sig",
			Alg: "RS256",
			Kid: kid,
			N:   base64.RawURLEncoding.EncodeToString(k.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes()),
		})
	}
	return json.Marshal(set)
}

// OpenIDConfiguration returns the minimal discovery document API Gateway's JWT
// authorizer reads to find the JWKS.
func OpenIDConfiguration(issuer string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"issuer":                                issuer,
		"jwks_uri":                              issuer + "/.well-known/jwks.json",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}
