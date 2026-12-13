package googleid_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gameservices/internal/googleid"
	"gameservices/internal/tokens"
)

const clientID = "client-1.apps.googleusercontent.com"

// fakeGoogle serves a key set and signs ID tokens with its keys.
type fakeGoogle struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	keys    map[string]*rsa.PrivateKey
	maxAge  string
	fail    bool
	fetches atomic.Int64
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	f := &fakeGoogle{t: t, keys: map[string]*rsa.PrivateKey{}, maxAge: "3600"}
	f.addKey("g1")
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.fetches.Add(1)
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.fail {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		pub := map[string]*rsa.PublicKey{}
		for kid, k := range f.keys {
			pub[kid] = &k.PublicKey
		}
		body, err := tokens.JWKS(pub)
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Cache-Control", "public, max-age="+f.maxAge+", must-revalidate")
		_, _ = w.Write(body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGoogle) addKey(kid string) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	f.keys[kid] = k
	f.mu.Unlock()
}

func (f *fakeGoogle) dropKey(kid string) {
	f.mu.Lock()
	delete(f.keys, kid)
	f.mu.Unlock()
}

// claims are an ID token's claims; tests change fields to break them.
type claims struct {
	Iss, Aud, Azp, Sub, Nonce string
	Exp                       time.Time
}

func (f *fakeGoogle) sign(kid string, c claims) string {
	f.t.Helper()
	f.mu.Lock()
	key := f.keys[kid]
	f.mu.Unlock()
	if key == nil {
		// Sign with a key the server never published.
		var err error
		if key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			f.t.Fatal(err)
		}
	}
	m := jwt.MapClaims{"iss": c.Iss, "aud": c.Aud, "sub": c.Sub, "nonce": c.Nonce, "exp": c.Exp.Unix(), "email": "someone@example.com"}
	if c.Azp != "" {
		m["azp"] = c.Azp
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, m)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(key)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

func setup(t *testing.T) (*fakeGoogle, *googleid.Verifier, *clock, claims) {
	t.Helper()
	f := newFakeGoogle(t)
	clk := &clock{now: time.Unix(1_800_000_000, 0)}
	v, err := googleid.New(googleid.Config{ClientID: clientID, KeysURL: f.srv.URL, Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	good := claims{Iss: "https://accounts.google.com", Aud: clientID, Azp: clientID, Sub: "1234567890", Nonce: "n-1", Exp: clk.Now().Add(time.Hour)}
	return f, v, clk, good
}

func TestVerifyAcceptsGoodTokens(t *testing.T) {
	f, v, _, good := setup(t)
	for _, iss := range []string{"https://accounts.google.com", "accounts.google.com"} {
		c := good
		c.Iss = iss
		sub, err := v.Verify(context.Background(), f.sign("g1", c), "n-1")
		if err != nil || sub != "1234567890" {
			t.Errorf("issuer %s: got %q, %v", iss, sub, err)
		}
	}
	c := good
	c.Azp = ""
	if _, err := v.Verify(context.Background(), f.sign("g1", c), "n-1"); err != nil {
		t.Errorf("no azp: %v", err)
	}
	if n := f.fetches.Load(); n != 1 {
		t.Errorf("fetched keys %d times, want 1", n)
	}
}

func TestVerifyRejectsBadTokens(t *testing.T) {
	f, v, clk, good := setup(t)
	cases := map[string]func(c *claims) (kid, nonce string){
		"wrong issuer":   func(c *claims) (string, string) { c.Iss = "https://evil.example"; return "g1", "n-1" },
		"wrong audience": func(c *claims) (string, string) { c.Aud = "other-client"; return "g1", "n-1" },
		"wrong azp":      func(c *claims) (string, string) { c.Azp = "other-client"; return "g1", "n-1" },
		"wrong nonce":    func(c *claims) (string, string) { return "g1", "n-2" },
		"no nonce":       func(c *claims) (string, string) { c.Nonce = ""; return "g1", "" },
		"expired":        func(c *claims) (string, string) { c.Exp = clk.Now().Add(-time.Second); return "g1", "n-1" },
		"no subject":     func(c *claims) (string, string) { c.Sub = ""; return "g1", "n-1" },
		"unknown key":    func(c *claims) (string, string) { return "unpublished", "n-1" },
	}
	for name, breakIt := range cases {
		c := good
		kid, nonce := breakIt(&c)
		if _, err := v.Verify(context.Background(), f.sign(kid, c), nonce); !errors.Is(err, googleid.ErrInvalidToken) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// Signed by another key under a published key ID: the verifier still
	// holds the published key.
	f.addKey("g1")
	if _, err := v.Verify(context.Background(), f.sign("g1", good), "n-1"); !errors.Is(err, googleid.ErrInvalidToken) {
		t.Errorf("wrong signature: got %v", err)
	}
	for _, bad := range []string{"", "a.b.c", "not a token"} {
		if _, err := v.Verify(context.Background(), bad, "n-1"); !errors.Is(err, googleid.ErrInvalidToken) {
			t.Errorf("malformed %q: got %v", bad, err)
		}
	}
}

func TestVerifyRejectsOtherAlgorithms(t *testing.T) {
	_, v, clk, good := setup(t)
	m := jwt.MapClaims{"iss": good.Iss, "aud": good.Aud, "sub": good.Sub, "nonce": good.Nonce, "exp": clk.Now().Add(time.Hour).Unix()}
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, m)
	hs.Header["kid"] = "g1"
	hsTok, _ := hs.SignedString([]byte("secret-secret-secret-secret-1234"))
	none := jwt.NewWithClaims(jwt.SigningMethodNone, m)
	none.Header["kid"] = "g1"
	noneTok, _ := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	for _, tok := range []string{hsTok, noneTok} {
		if _, err := v.Verify(context.Background(), tok, "n-1"); !errors.Is(err, googleid.ErrInvalidToken) {
			t.Errorf("got %v", err)
		}
	}
}

func TestKeyRotation(t *testing.T) {
	f, v, clk, good := setup(t)
	if _, err := v.Verify(context.Background(), f.sign("g1", good), "n-1"); err != nil {
		t.Fatal(err)
	}
	// Google publishes a new key and signs with it before the cache expires.
	f.addKey("g2")
	tok := f.sign("g2", good)
	// Within a minute of the last fetch, an unknown key ID does not refetch.
	if _, err := v.Verify(context.Background(), tok, "n-1"); !errors.Is(err, googleid.ErrInvalidToken) {
		t.Fatalf("refetched within a minute: %v", err)
	}
	if n := f.fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}
	clk.add(2 * time.Minute)
	if _, err := v.Verify(context.Background(), tok, "n-1"); err != nil {
		t.Fatalf("new key: %v", err)
	}
	if n := f.fetches.Load(); n != 2 {
		t.Fatalf("fetches = %d, want 2", n)
	}
	// A key Google has dropped stops working once the cache expires.
	clk.add(2 * time.Hour)
	good.Exp = clk.Now().Add(time.Hour)
	oldKeyTok := f.sign("g1", good)
	f.dropKey("g1")
	if _, err := v.Verify(context.Background(), f.sign("g2", good), "n-1"); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if n := f.fetches.Load(); n != 3 {
		t.Fatalf("fetches = %d, want 3", n)
	}
	if _, err := v.Verify(context.Background(), oldKeyTok, "n-1"); !errors.Is(err, googleid.ErrInvalidToken) {
		t.Fatalf("dropped key: got %v", err)
	}
}

func TestUnknownKeyFloodFetchesOnce(t *testing.T) {
	f, v, _, good := setup(t)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = v.Verify(context.Background(), f.sign("made-up", good), "n-1")
		}()
	}
	wg.Wait()
	if n := f.fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d, want 1", n)
	}
}

func TestKeysUnavailable(t *testing.T) {
	f, v, _, good := setup(t)
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	_, err := v.Verify(context.Background(), f.sign("g1", good), "n-1")
	if !errors.Is(err, googleid.ErrKeysUnavailable) || !v.IsUnavailable(err) {
		t.Fatalf("got %v", err)
	}
}

func TestCacheLifetimeFollowsMaxAge(t *testing.T) {
	f, v, clk, good := setup(t)
	f.mu.Lock()
	f.maxAge = "300"
	f.mu.Unlock()
	if _, err := v.Verify(context.Background(), f.sign("g1", good), "n-1"); err != nil {
		t.Fatal(err)
	}
	clk.add(4 * time.Minute)
	if _, err := v.Verify(context.Background(), f.sign("g1", good), "n-1"); err != nil {
		t.Fatal(err)
	}
	if n := f.fetches.Load(); n != 1 {
		t.Fatalf("fetches = %d before max-age, want 1", n)
	}
	clk.add(2 * time.Minute)
	if _, err := v.Verify(context.Background(), f.sign("g1", good), "n-1"); err != nil {
		t.Fatal(err)
	}
	if n := f.fetches.Load(); n != 2 {
		t.Fatalf("fetches = %d after max-age, want 2", n)
	}
}

func TestParseKeySetSkipsUnusableKeys(t *testing.T) {
	if _, err := googleid.ParseKeySet([]byte(`{"keys":[{"kty":"EC","kid":"e"}]}`)); err == nil {
		t.Error("set with no RSA key accepted")
	}
	if _, err := googleid.ParseKeySet([]byte(`{"keys":[{"kty":"RSA","kid":"small","n":"AQAB","e":"AQAB"}]}`)); err == nil {
		t.Error("short RSA key accepted")
	}
}
