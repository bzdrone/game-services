package keys_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gameservices/internal/app"
	"gameservices/internal/boardfiles"
	"gameservices/internal/keys"
	"gameservices/internal/pow"
	"gameservices/internal/store"
	"gameservices/internal/tokens"
)

// fakeStore is an in-memory keys.Store that records every write.
type fakeStore struct {
	values  map[string]string
	tags    map[string]map[string]string
	puts    []string
	failPut string
}

func newFakeStore() *fakeStore {
	return &fakeStore{values: map[string]string{}, tags: map[string]map[string]string{}}
}

func (f *fakeStore) Exists(_ context.Context, name string) (bool, error) {
	_, ok := f.values[name]
	return ok, nil
}

func (f *fakeStore) PutSecret(_ context.Context, name, value string, tags map[string]string) error {
	if name == f.failPut {
		return errors.New("simulated failure")
	}
	if _, ok := f.values[name]; ok {
		return keys.ErrParameterExists
	}
	f.values[name] = value
	f.tags[name] = tags
	f.puts = append(f.puts, name)
	return nil
}

func (f *fakeStore) GetSecret(_ context.Context, name string) (string, error) {
	v, ok := f.values[name]
	if !ok {
		return "", errors.New("not found")
	}
	return v, nil
}

func setup() keys.Setup {
	return keys.Setup{
		Issuer:          "https://issuer.example.com",
		KeyID:           "test-1",
		SigningKeyParam: "/example/test/signing-key",
		MACKeyParam:     "/example/test/mac-key",
		Tags:            map[string]string{"Project": "example"},
	}
}

func TestEncodingRoundTrip(t *testing.T) {
	k, err := keys.NewSigningKey()
	if err != nil {
		t.Fatal(err)
	}
	text, err := keys.EncodeSigningKey(k)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, "-----BEGIN PRIVATE KEY-----") {
		t.Fatalf("not PKCS#8 PEM: %.30q", text)
	}
	back, err := keys.ParseSigningKey(text)
	if err != nil || !back.Equal(k) {
		t.Fatalf("round trip failed: %v", err)
	}

	mac, _ := keys.NewMACKey()
	macBack, err := keys.ParseMACKey(keys.EncodeMACKey(mac) + "\n")
	if err != nil || !bytes.Equal(mac, macBack) {
		t.Fatalf("MAC round trip failed: %v", err)
	}
}

func TestParseRejectsWeakOrWrongKeys(t *testing.T) {
	if _, err := keys.ParseMACKey(base64.StdEncoding.EncodeToString(make([]byte, 16))); err == nil {
		t.Error("short MAC key accepted")
	}
	if _, err := keys.ParseMACKey("not base64!"); err == nil {
		t.Error("garbage MAC key accepted")
	}
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	if _, err := keys.ParseSigningKey(pemPKCS8(t, small)); err == nil {
		t.Error("1024-bit key accepted")
	}
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if _, err := keys.ParseSigningKey(pemPKCS8(t, ec)); err == nil {
		t.Error("non-RSA key accepted")
	}
	if _, err := keys.ParseSigningKey("garbage"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestValidate(t *testing.T) {
	bad := []func(*keys.Setup){
		func(s *keys.Setup) { s.Issuer = "http://issuer.example.com" },
		func(s *keys.Setup) { s.Issuer = "https://issuer.example.com/" },
		func(s *keys.Setup) { s.KeyID = "" },
		func(s *keys.Setup) { s.KeyID = "has space" },
		func(s *keys.Setup) { s.SigningKeyParam = "no-leading-slash" },
		func(s *keys.Setup) { s.MACKeyParam = s.SigningKeyParam },
	}
	for i, mutate := range bad {
		s := setup()
		mutate(&s)
		if s.Validate() == nil {
			t.Errorf("case %d accepted: %+v", i, s)
		}
	}
	if err := setup().Validate(); err != nil {
		t.Fatalf("valid setup rejected: %v", err)
	}
}

// TestCreatedKeysWorkWithTheService runs the real service with exactly what
// Create stored, and checks its access tokens verify against the written JWKS.
func TestCreatedKeysWorkWithTheService(t *testing.T) {
	st := newFakeStore()
	s := setup()
	out := t.TempDir()
	res, err := keys.Create(context.Background(), st, s, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.puts) != 2 || st.tags[s.SigningKeyParam]["Project"] != "example" {
		t.Fatalf("unexpected writes: %v %v", st.puts, st.tags)
	}

	// Files: right issuer and key ID, no private material.
	config := readJSON(t, filepath.Join(out, ".well-known", "openid-configuration"))
	if config["issuer"] != s.Issuer || config["jwks_uri"] != s.Issuer+"/.well-known/jwks.json" {
		t.Fatalf("openid-configuration: %v", config)
	}
	for _, f := range res.Files {
		b, _ := os.ReadFile(f)
		if bytes.Contains(b, []byte("PRIVATE")) || bytes.Contains(b, []byte(`"d"`)) {
			t.Fatalf("%s contains private key material", f)
		}
	}
	published := jwksKey(t, filepath.Join(out, ".well-known", "jwks.json"), s.KeyID)
	if keys.Fingerprint(published) != res.Fingerprint {
		t.Fatal("fingerprint does not match the published key")
	}

	// Load the keys the way cmd/api does, and run the service.
	signing, err := keys.ParseSigningKey(st.values[s.SigningKeyParam])
	if err != nil {
		t.Fatal(err)
	}
	mac, err := keys.ParseMACKey(st.values[s.MACKeyParam])
	if err != nil {
		t.Fatal(err)
	}
	built, err := app.Build(app.Settings{Issuer: s.Issuer, SigningKey: signing, SigningKeyID: s.KeyID, MACKey: mac, PowDifficulty: pow.Fixed(4), Store: store.NewMemory(),
		Leaderboard: store.NewMemoryLeaderboard(), BoardFiles: boardfiles.NewMemory(), BoardURL: "http://boards.invalid"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(built.Handler)
	defer srv.Close()
	access := createPlayer(t, srv.URL)

	// A verifier that knows only the published JWKS accepts the token.
	v := tokens.NewVerifier(map[string]*rsa.PublicKey{s.KeyID: published}, s.Issuer, nil)
	if _, err := v.VerifyAccessToken(access); err != nil {
		t.Fatalf("token does not verify against the published JWKS: %v", err)
	}
}

func TestCreateNeverReplacesParameters(t *testing.T) {
	st := newFakeStore()
	s := setup()
	st.values[s.MACKeyParam] = "existing"
	_, err := keys.Create(context.Background(), st, s, t.TempDir())
	if !errors.Is(err, keys.ErrParameterExists) {
		t.Fatalf("got %v", err)
	}
	if len(st.puts) != 0 || st.values[s.MACKeyParam] != "existing" {
		t.Fatal("Create wrote despite an existing parameter")
	}
}

func TestCreateChecksFilesBeforeStoring(t *testing.T) {
	st := newFakeStore()
	out := t.TempDir()
	os.MkdirAll(filepath.Join(out, ".well-known"), 0o755)
	os.WriteFile(filepath.Join(out, ".well-known", "jwks.json"), []byte("{}"), 0o644)
	if _, err := keys.Create(context.Background(), st, setup(), out); err == nil {
		t.Fatal("Create accepted an output folder with existing files")
	}
	if len(st.puts) != 0 {
		t.Fatal("Create stored keys before checking the output folder")
	}
}

func TestCreateReportsPartialStore(t *testing.T) {
	st := newFakeStore()
	s := setup()
	st.failPut = s.MACKeyParam
	_, err := keys.Create(context.Background(), st, s, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "signing key was stored") {
		t.Fatalf("got %v", err)
	}
}

func TestRebuildFilesMatchesCreate(t *testing.T) {
	st := newFakeStore()
	s := setup()
	first := t.TempDir()
	if _, err := keys.Create(context.Background(), st, s, first); err != nil {
		t.Fatal(err)
	}
	puts := len(st.puts)
	second := t.TempDir()
	s.MACKeyParam = "" // not needed to rebuild files
	if _, err := keys.RebuildFiles(context.Background(), st, s, second); err != nil {
		t.Fatal(err)
	}
	if len(st.puts) != puts {
		t.Fatal("RebuildFiles wrote to the store")
	}
	for _, rel := range []string{keys.OpenIDConfigurationPath, keys.JWKSPath} {
		a, _ := os.ReadFile(filepath.Join(first, rel))
		b, _ := os.ReadFile(filepath.Join(second, rel))
		if !bytes.Equal(a, b) {
			t.Fatalf("%s differs after rebuild", rel)
		}
	}
}

func pemPKCS8(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// jwksKey decodes the RSA key with kid from a JWKS file, independently of the
// code that wrote it.
func jwksKey(t *testing.T, path, kid string) *rsa.PublicKey {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var set struct {
		Keys []struct{ Kty, Alg, Use, Kid, N, E string } `json:"keys"`
	}
	if err := json.Unmarshal(b, &set); err != nil {
		t.Fatal(err)
	}
	for _, k := range set.Keys {
		if k.Kid != kid {
			continue
		}
		if k.Kty != "RSA" || k.Alg != "RS256" || k.Use != "sig" {
			t.Fatalf("unexpected key fields: %+v", k)
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			t.Fatal("bad base64url in JWKS")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	t.Fatalf("kid %q not in JWKS", kid)
	return nil
}

func createPlayer(t *testing.T, base string) string {
	t.Helper()
	resp, err := http.Get(base + "/v1/challenges")
	if err != nil {
		t.Fatal(err)
	}
	var ch struct {
		Challenge  string `json:"challenge"`
		Difficulty int    `json:"difficulty"`
	}
	json.NewDecoder(resp.Body).Decode(&ch)
	resp.Body.Close()
	body, _ := json.Marshal(map[string]any{"challenge": ch.Challenge, "nonce": pow.Solve(ch.Challenge, ch.Difficulty)})
	resp, err = http.Post(base+"/v1/players", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var created struct {
		AccessToken string `json:"access_token"`
	}
	json.NewDecoder(resp.Body).Decode(&created)
	if resp.StatusCode != http.StatusCreated || created.AccessToken == "" {
		t.Fatalf("create player: %d", resp.StatusCode)
	}
	return created.AccessToken
}
