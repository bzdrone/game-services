// Package googleid checks Google ID tokens: their signature against Google's
// published keys, and the claims a linking request depends on. Only the
// Google account ID (the sub claim) is returned; email, name and the rest are
// never read.
package googleid

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// KeysURL is Google's published key set, the jwks_uri of its discovery
// document at https://accounts.google.com/.well-known/openid-configuration.
const KeysURL = "https://www.googleapis.com/oauth2/v3/certs"

const (
	maxTokenBytes   = 4096
	maxKeySetBytes  = 64 << 10
	maxSubjectBytes = 255
	// minRefetch limits fetches for an unknown key ID, so tokens naming made-up
	// key IDs cannot make the service fetch Google's keys more than once a
	// minute.
	minRefetch = time.Minute
	// Bounds on how long fetched keys are kept, whatever Cache-Control says.
	minKeyLifetime     = time.Minute
	defaultKeyLifetime = time.Hour
	maxKeyLifetime     = 24 * time.Hour
	fetchTimeout       = 5 * time.Second
)

// Google's two issuer spellings, both documented as valid.
var issuers = []string{"https://accounts.google.com", "accounts.google.com"}

var (
	// ErrInvalidToken means the ID token failed a check.
	ErrInvalidToken = errors.New("googleid: invalid ID token")
	// ErrKeysUnavailable means Google's keys could not be fetched.
	ErrKeysUnavailable = errors.New("googleid: Google's keys are unavailable")
)

// Config configures a Verifier.
type Config struct {
	// ClientID is the OAuth client ID the tokens must be issued to. It is public.
	ClientID string
	// KeysURL defaults to Google's key set; tests point it at a fake.
	KeysURL string
	// HTTPClient defaults to a client with a short timeout.
	HTTPClient *http.Client
	// Now defaults to the system clock.
	Now func() time.Time
}

// Verifier checks ID tokens. It is safe for concurrent use.
type Verifier struct {
	clientID string
	keysURL  string
	http     *http.Client
	now      func() time.Time

	mu        sync.Mutex // guards the fields below
	keys      map[string]*rsa.PublicKey
	keysUntil time.Time
	lastFetch time.Time

	fetchMu sync.Mutex // held while fetching, so only one fetch runs at a time
}

// New returns a Verifier.
func New(c Config) (*Verifier, error) {
	if c.ClientID == "" {
		return nil, errors.New("googleid: client ID is required")
	}
	if c.KeysURL == "" {
		c.KeysURL = KeysURL
	}
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Timeout: fetchTimeout}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Verifier{clientID: c.ClientID, keysURL: c.KeysURL, http: c.HTTPClient, now: c.Now}, nil
}

// ClientID returns the configured client ID.
func (v *Verifier) ClientID() string { return v.clientID }

// IsUnavailable reports whether err from Verify means Google's keys could not
// be fetched, rather than that the token is bad.
func (v *Verifier) IsUnavailable(err error) bool { return errors.Is(err, ErrKeysUnavailable) }

type claims struct {
	jwt.RegisteredClaims
	AuthorizedParty string `json:"azp"`
	Nonce           string `json:"nonce"`
}

// Verify checks token and returns its Google account ID. nonce is the value
// the token's nonce claim must equal. It returns ErrInvalidToken for a bad
// token and ErrKeysUnavailable if Google's keys could not be fetched.
func (v *Verifier) Verify(ctx context.Context, token, nonce string) (string, error) {
	if len(token) > maxTokenBytes || nonce == "" {
		return "", ErrInvalidToken
	}
	var c claims
	var keyErr error
	_, err := jwt.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		key, err := v.key(ctx, kid)
		if err != nil {
			keyErr = err
		}
		return key, err
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithAudience(v.clientID),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(v.now),
	)
	if errors.Is(keyErr, ErrKeysUnavailable) {
		return "", ErrKeysUnavailable
	}
	if err != nil {
		return "", ErrInvalidToken
	}
	if !isGoogleIssuer(c.Issuer) {
		return "", ErrInvalidToken
	}
	if c.AuthorizedParty != "" && c.AuthorizedParty != v.clientID {
		return "", ErrInvalidToken
	}
	if subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1 {
		return "", ErrInvalidToken
	}
	if c.Subject == "" || len(c.Subject) > maxSubjectBytes {
		return "", ErrInvalidToken
	}
	return c.Subject, nil
}

func isGoogleIssuer(iss string) bool {
	for _, want := range issuers {
		if iss == want {
			return true
		}
	}
	return false
}

var errUnknownKey = errors.New("googleid: unknown key ID")

// key returns the public key for kid, fetching Google's keys when the cache
// has expired, or when kid is unknown and the last fetch is over a minute old.
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if kid == "" {
		return nil, errUnknownKey
	}
	if k, fresh, _ := v.cached(kid); k != nil && fresh {
		return k, nil
	}
	v.fetchMu.Lock()
	defer v.fetchMu.Unlock()
	// Another request may have fetched while this one waited.
	k, fresh, recent := v.cached(kid)
	if k != nil && fresh {
		return k, nil
	}
	if k == nil && fresh && recent {
		return nil, errUnknownKey
	}
	if err := v.fetch(ctx); err != nil {
		return nil, err
	}
	if k, _, _ := v.cached(kid); k != nil {
		return k, nil
	}
	return nil, errUnknownKey
}

// cached returns the cached key for kid (nil if none), whether the cache is
// still fresh, and whether the last fetch was under a minute ago.
func (v *Verifier) cached(kid string) (*rsa.PublicKey, bool, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now()
	return v.keys[kid], now.Before(v.keysUntil), now.Sub(v.lastFetch) < minRefetch
}

func (v *Verifier) fetch(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	v.mu.Lock()
	v.lastFetch = v.now()
	v.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.keysURL, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrKeysUnavailable, err)
	}
	resp, err := v.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrKeysUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: status %d", ErrKeysUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxKeySetBytes+1))
	if err != nil || len(body) > maxKeySetBytes {
		return fmt.Errorf("%w: unreadable key set", ErrKeysUnavailable)
	}
	keys, err := ParseKeySet(body)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrKeysUnavailable, err)
	}
	v.mu.Lock()
	v.keys = keys
	v.keysUntil = v.now().Add(keyLifetime(resp.Header.Get("Cache-Control")))
	v.mu.Unlock()
	return nil
}

// keyLifetime reads max-age from a Cache-Control header, within bounds.
func keyLifetime(cacheControl string) time.Duration {
	for _, directive := range strings.Split(cacheControl, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(directive), "=")
		if !strings.EqualFold(name, "max-age") {
			continue
		}
		secs, err := strconv.Atoi(value)
		if err != nil {
			break
		}
		return min(max(time.Duration(secs)*time.Second, minKeyLifetime), maxKeyLifetime)
	}
	return defaultKeyLifetime
}

// ParseKeySet reads the RS256 signing keys from a JSON Web Key Set. Other
// keys are skipped; a set with no usable key is an error.
func ParseKeySet(body []byte) (map[string]*rsa.PublicKey, error) {
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Use string `json:"use"`
			Alg string `json:"alg"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != "RS256") {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if pub.N.BitLen() < 2048 || pub.E < 3 {
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("no usable keys")
	}
	return keys, nil
}
