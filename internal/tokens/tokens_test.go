package tokens

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestAccessTokenRoundTrip(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	key := testKey(t)
	s, err := NewSigner(key, "k1", "https://issuer.example", 15*time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := s.SignAccessToken("p_abc")
	if err != nil {
		t.Fatal(err)
	}
	v := NewVerifier(map[string]*rsa.PublicKey{"k1": &key.PublicKey}, "https://issuer.example", clock)
	id, err := v.VerifyAccessToken(tok)
	if err != nil || id != "p_abc" {
		t.Fatalf("got %q, %v", id, err)
	}

	// Expired.
	later := NewVerifier(map[string]*rsa.PublicKey{"k1": &key.PublicKey}, "https://issuer.example",
		func() time.Time { return now.Add(16 * time.Minute) })
	if _, err := later.VerifyAccessToken(tok); !errors.Is(err, ErrInvalidAccessToken) {
		t.Errorf("expired: got %v", err)
	}

	// Wrong issuer.
	other := NewVerifier(map[string]*rsa.PublicKey{"k1": &key.PublicKey}, "https://other.example", clock)
	if _, err := other.VerifyAccessToken(tok); err == nil {
		t.Error("wrong issuer accepted")
	}

	// Unknown key ID.
	noKey := NewVerifier(map[string]*rsa.PublicKey{"k2": &key.PublicKey}, "https://issuer.example", clock)
	if _, err := noKey.VerifyAccessToken(tok); err == nil {
		t.Error("unknown key ID accepted")
	}

	// Signed by a different key.
	otherKey := testKey(t)
	s2, _ := NewSigner(otherKey, "k1", "https://issuer.example", 15*time.Minute, clock)
	forged, _, _ := s2.SignAccessToken("p_abc")
	if _, err := v.VerifyAccessToken(forged); err == nil {
		t.Error("token from another key accepted")
	}
}

func TestAccessTokenRejectsOtherAlgorithms(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	key := testKey(t)
	v := NewVerifier(map[string]*rsa.PublicKey{"k1": &key.PublicKey}, "https://issuer.example", clock)
	claims := jwt.RegisteredClaims{
		Issuer: "https://issuer.example", Subject: "p_abc", Audience: jwt.ClaimStrings{Audience},
		ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
	}
	for _, method := range []jwt.SigningMethod{jwt.SigningMethodHS256, jwt.SigningMethodNone} {
		tok := jwt.NewWithClaims(method, claims)
		tok.Header["kid"] = "k1"
		var signed string
		var err error
		if method == jwt.SigningMethodNone {
			signed, err = tok.SignedString(jwt.UnsafeAllowNoneSignatureType)
		} else {
			signed, err = tok.SignedString([]byte("secret-secret-secret-secret-1234"))
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.VerifyAccessToken(signed); err == nil {
			t.Errorf("%s token accepted", method.Alg())
		}
	}
}

func TestRefreshToken(t *testing.T) {
	mac, _ := NewMAC(bytes.Repeat([]byte{3}, 32))
	tok, hash, err := NewRefreshToken(mac, "p_abc", "r_def")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseRefreshToken(mac, tok)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.PlayerID != "p_abc" || parsed.TokenID != "r_def" || !IsSecretMatch(parsed.Secret, hash) {
		t.Fatalf("unexpected parse %+v", parsed)
	}

	// Tampered player ID.
	if _, err := ParseRefreshToken(mac, strings.Replace(tok, "p_abc", "p_abd", 1)); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Errorf("tampered: got %v", err)
	}
	// Different key.
	other, _ := NewMAC(bytes.Repeat([]byte{4}, 32))
	if _, err := ParseRefreshToken(other, tok); !errors.Is(err, ErrInvalidRefreshToken) {
		t.Errorf("other key: got %v", err)
	}
	// Malformed.
	for _, s := range []string{"", "a.b.c", "p_a.r_b.c.d.e", "x_a.r_b.c.d"} {
		if _, err := ParseRefreshToken(mac, s); !errors.Is(err, ErrInvalidRefreshToken) {
			t.Errorf("malformed %q: got %v", s, err)
		}
	}
	if IsSecretMatch("wrong", hash) {
		t.Error("wrong secret matched")
	}
}

func TestMACRejectsShortKey(t *testing.T) {
	if _, err := NewMAC(make([]byte, 16)); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestMACPurposeSeparation(t *testing.T) {
	mac, _ := NewMAC(bytes.Repeat([]byte{5}, 32))
	tag := mac.Tag("a", "x")
	if mac.HasValidTag(tag, "b", "x") {
		t.Fatal("tag accepted for another purpose")
	}
}

func TestLinkNonce(t *testing.T) {
	mac, _ := NewMAC(bytes.Repeat([]byte{6}, 32))
	now := time.Unix(1_800_000_000, 0)
	nonce, err := NewLinkNonce(mac, "p_abc", now.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(nonce, "p_abc") {
		t.Error("nonce reveals the player ID")
	}
	if err := CheckLinkNonce(mac, nonce, "p_abc", now); err != nil {
		t.Fatalf("valid nonce: %v", err)
	}
	if err := CheckLinkNonce(mac, nonce, "p_abc", now.Add(10*time.Minute)); err != nil {
		t.Errorf("at expiry: %v", err)
	}
	if err := CheckLinkNonce(mac, nonce, "p_abc", now.Add(10*time.Minute+time.Second)); !errors.Is(err, ErrInvalidLinkNonce) {
		t.Errorf("expired: got %v", err)
	}
	if err := CheckLinkNonce(mac, nonce, "p_other", now); !errors.Is(err, ErrInvalidLinkNonce) {
		t.Errorf("other player: got %v", err)
	}
	parts := strings.Split(nonce, ".")
	later := strings.Join([]string{"9999999999", parts[1], parts[2]}, ".")
	if err := CheckLinkNonce(mac, later, "p_abc", now); !errors.Is(err, ErrInvalidLinkNonce) {
		t.Errorf("extended expiry: got %v", err)
	}
	// A tag for another purpose with the same parts is refused.
	refreshTag := mac.Tag(refreshPurpose, "p_abc", parts[0], parts[1])
	if err := CheckLinkNonce(mac, parts[0]+"."+parts[1]+"."+refreshTag, "p_abc", now); !errors.Is(err, ErrInvalidLinkNonce) {
		t.Errorf("other purpose: got %v", err)
	}
	for _, s := range []string{"", "a.b", "a.b.c.d", strings.Repeat("a", 200)} {
		if err := CheckLinkNonce(mac, s, "p_abc", now); !errors.Is(err, ErrInvalidLinkNonce) {
			t.Errorf("malformed %q: got %v", s, err)
		}
	}
}
