// Package app wires the login service from keys and settings. Both the
// Lambda entry point and the local server use it.
package app

import (
	"crypto/rsa"
	"net/http"
	"time"

	"gameservices/internal/httpapi"
	"gameservices/internal/login"
	"gameservices/internal/pow"
	"gameservices/internal/store"
	"gameservices/internal/tokens"
)

// Settings configures the service.
type Settings struct {
	Issuer         string
	SigningKey     *rsa.PrivateKey
	SigningKeyID   string
	MACKey         []byte
	PowDifficulty  pow.Difficulty
	AccessTokenTTL time.Duration
	ChallengeTTL   time.Duration
	Store          store.Store
	Now            func() time.Time
}

// Built holds the wired service and its HTTP handler.
type Built struct {
	Handler  http.Handler
	Verifier *tokens.Verifier
	Service  *login.Service
}

// Build wires the service. Zero lifetimes default to 15 minutes for access
// tokens and 2 minutes for challenges.
func Build(s Settings) (*Built, error) {
	if s.AccessTokenTTL == 0 {
		s.AccessTokenTTL = 15 * time.Minute
	}
	if s.ChallengeTTL == 0 {
		s.ChallengeTTL = 2 * time.Minute
	}
	signer, err := tokens.NewSigner(s.SigningKey, s.SigningKeyID, s.Issuer, s.AccessTokenTTL, s.Now)
	if err != nil {
		return nil, err
	}
	mac, err := tokens.NewMAC(s.MACKey)
	if err != nil {
		return nil, err
	}
	issuer, err := pow.NewIssuer(mac, s.PowDifficulty, s.ChallengeTTL, s.Now)
	if err != nil {
		return nil, err
	}
	verifier := tokens.NewVerifier(map[string]*rsa.PublicKey{s.SigningKeyID: &s.SigningKey.PublicKey}, s.Issuer, s.Now)
	svc := login.NewService(s.Store, signer, mac, issuer, s.Now)
	return &Built{Handler: httpapi.New(svc, verifier), Verifier: verifier, Service: svc}, nil
}

// WellKnownHandler serves the OpenID configuration and JWKS documents. On AWS
// these are static files on CloudFront; the local server serves them itself.
func WellKnownHandler(issuer, keyID string, key *rsa.PublicKey) (http.Handler, error) {
	jwks, err := tokens.JWKS(map[string]*rsa.PublicKey{keyID: key})
	if err != nil {
		return nil, err
	}
	config, err := tokens.OpenIDConfiguration(issuer)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	serve := func(body []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "public, max-age=300")
			_, _ = w.Write(body)
		}
	}
	mux.HandleFunc("GET /.well-known/jwks.json", serve(jwks))
	mux.HandleFunc("GET /.well-known/openid-configuration", serve(config))
	return mux, nil
}
