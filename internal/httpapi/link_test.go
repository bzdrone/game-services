package httpapi_test

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"gameservices/internal/app"
	"gameservices/internal/tokens"
)

const googleClientID = "test-client.apps.googleusercontent.com"

// fakeGoogle publishes one signing key and signs ID tokens with it.
type fakeGoogle struct {
	t   *testing.T
	key *rsa.PrivateKey
	srv *httptest.Server
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwks, err := tokens.JWKS(map[string]*rsa.PublicKey{"g1": &key.PublicKey})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(jwks)
	}))
	t.Cleanup(srv.Close)
	return &fakeGoogle{t: t, key: key, srv: srv}
}

// idToken returns an ID token for Google account sub with nonce.
func (g *fakeGoogle) idToken(sub, nonce string) string {
	g.t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": "https://accounts.google.com", "aud": googleClientID, "azp": googleClientID,
		"sub": sub, "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = "g1"
	s, err := tok.SignedString(g.key)
	if err != nil {
		g.t.Fatal(err)
	}
	return s
}

func newLinkHarness(t *testing.T) (*harness, *fakeGoogle) {
	g := newFakeGoogle(t)
	h := newHarness(t, func(s *app.Settings) {
		s.GoogleClientID = googleClientID
		s.GoogleKeysURL = g.srv.URL
	})
	return h, g
}

// link runs the service side of the flow: a nonce, then the ID token Google
// would return for sub.
func (h *harness) link(g *fakeGoogle, access, sub string) (int, map[string]any) {
	h.t.Helper()
	status, n := h.do("POST", "/v1/me/link-nonces", access, nil)
	if status != 200 || n["google_client_id"] != googleClientID {
		h.t.Fatalf("nonce: %d %v", status, n)
	}
	nonce := n["nonce"].(string)
	return h.do("POST", "/v1/me/links/google", access, map[string]any{"id_token": g.idToken(sub, nonce), "nonce": nonce})
}

func errorCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	code, _ := e["code"].(string)
	return code
}

func linked(t *testing.T, h *harness, access string) []any {
	t.Helper()
	status, me := h.do("GET", "/v1/me", access, nil)
	if status != 200 {
		t.Fatalf("me: %d %v", status, me)
	}
	l, ok := me["linked"].([]any)
	if !ok {
		t.Fatalf("me has no linked list: %v", me)
	}
	return l
}

func TestLinkingUnavailableWithoutGoogle(t *testing.T) {
	h := newHarness(t)
	access := h.createPlayer()["access_token"].(string)
	if status, out := h.do("POST", "/v1/me/link-nonces", access, nil); status != 503 || errorCode(out) != "linking_unavailable" {
		t.Fatalf("nonce: %d %v", status, out)
	}
	if status, out := h.do("POST", "/v1/me/links/google", access, map[string]any{"id_token": "x", "nonce": "y"}); status != 503 || errorCode(out) != "linking_unavailable" {
		t.Fatalf("link: %d %v", status, out)
	}
	if l := linked(t, h, access); len(l) != 0 {
		t.Fatalf("guest linked: %v", l)
	}
}

func TestLinkThenSignInElsewhere(t *testing.T) {
	h, g := newLinkHarness(t)
	a := h.createPlayer()
	accessA := a["access_token"].(string)

	status, n := h.do("POST", "/v1/me/link-nonces", accessA, nil)
	if status != 200 || n["expires_in"].(float64) < 590 || n["expires_in"].(float64) > 600 {
		t.Fatalf("nonce: %d %v", status, n)
	}
	if status, out := h.link(g, accessA, "111"); status != 200 || out["result"] != "linked" {
		t.Fatalf("link: %d %v", status, out)
	}
	if l := linked(t, h, accessA); len(l) != 1 || l[0] != "google" {
		t.Fatalf("linked: %v", l)
	}
	// Linking the same account again changes nothing.
	if status, out := h.link(g, accessA, "111"); status != 200 || out["result"] != "linked" {
		t.Fatalf("relink: %d %v", status, out)
	}

	// A new computer starts as a guest, then signs in with the same account.
	b := h.createPlayer()
	accessB := b["access_token"].(string)
	status, out := h.link(g, accessB, "111")
	if status != 200 || out["result"] != "switched" || out["player_id"] != a["player_id"] || out["display_name"] != a["display_name"] {
		t.Fatalf("switch: %d %v", status, out)
	}
	if out["refresh_token"] == a["refresh_token"] {
		t.Fatal("switch reused the first device's refresh token")
	}
	// The new refresh token works for the linked player.
	status, sess := h.do("POST", "/v1/sessions", "", map[string]any{"refresh_token": out["refresh_token"]})
	if status != 200 {
		t.Fatalf("refresh: %d %v", status, sess)
	}
	if _, me := h.do("GET", "/v1/me", sess["access_token"].(string), nil); me["player_id"] != a["player_id"] {
		t.Fatalf("switched token is for %v", me["player_id"])
	}
	// The second computer's guest is unchanged and unlinked.
	if l := linked(t, h, accessB); len(l) != 0 {
		t.Fatalf("guest became linked: %v", l)
	}
	// The first device's token still works.
	if status, _ := h.do("POST", "/v1/sessions", "", map[string]any{"refresh_token": a["refresh_token"]}); status != 200 {
		t.Fatalf("first device: %d", status)
	}
}

func TestPlayerLinksOneGoogleAccount(t *testing.T) {
	h, g := newLinkHarness(t)
	accessA := h.createPlayer()["access_token"].(string)
	if status, out := h.link(g, accessA, "111"); status != 200 || out["result"] != "linked" {
		t.Fatalf("link: %d %v", status, out)
	}
	if status, out := h.link(g, accessA, "222"); status != 409 || errorCode(out) != "already_linked" {
		t.Fatalf("second account: %d %v", status, out)
	}
	// The second account was not linked to anyone.
	accessC := h.createPlayer()["access_token"].(string)
	if status, out := h.link(g, accessC, "222"); status != 200 || out["result"] != "linked" {
		t.Fatalf("second account for another player: %d %v", status, out)
	}
}

func TestDeletingLinkedPlayerFreesTheAccount(t *testing.T) {
	h, g := newLinkHarness(t)
	accessA := h.createPlayer()["access_token"].(string)
	if status, out := h.link(g, accessA, "111"); status != 200 {
		t.Fatalf("link: %d %v", status, out)
	}
	if status, _ := h.do("DELETE", "/v1/me", accessA, nil); status != 204 {
		t.Fatalf("delete: %d", status)
	}
	accessB := h.createPlayer()["access_token"].(string)
	if status, out := h.link(g, accessB, "111"); status != 200 || out["result"] != "linked" {
		t.Fatalf("after delete: %d %v", status, out)
	}
}

func TestBadLinksNeverReachStorage(t *testing.T) {
	h, g := newLinkHarness(t)
	accessA := h.createPlayer()["access_token"].(string)
	accessB := h.createPlayer()["access_token"].(string)
	_, nb := h.do("POST", "/v1/me/link-nonces", accessB, nil)
	nonceB := nb["nonce"].(string)
	_, na := h.do("POST", "/v1/me/link-nonces", accessA, nil)
	nonceA := na["nonce"].(string)
	before := h.store.calls.Load()

	cases := []struct {
		name, token string
		body        map[string]any
		want        int
		code        string
	}{
		{"no access token", "", map[string]any{"id_token": g.idToken("111", nonceA), "nonce": nonceA}, 401, "missing_token"},
		{"another player's nonce", accessA, map[string]any{"id_token": g.idToken("111", nonceB), "nonce": nonceB}, 401, "invalid_link"},
		{"token for another nonce", accessA, map[string]any{"id_token": g.idToken("111", nonceB), "nonce": nonceA}, 401, "invalid_link"},
		{"forged nonce", accessA, map[string]any{"id_token": g.idToken("111", "1.2.3"), "nonce": "1.2.3"}, 401, "invalid_link"},
		{"garbage token", accessA, map[string]any{"id_token": "nope", "nonce": nonceA}, 401, "invalid_link"},
		{"unknown field", accessA, map[string]any{"id_token": "nope", "nonce": nonceA, "email": "x"}, 400, "invalid_json"},
	}
	for _, tc := range cases {
		status, out := h.do("POST", "/v1/me/links/google", tc.token, tc.body)
		if status != tc.want || errorCode(out) != tc.code {
			t.Errorf("%s: got %d %v, want %d %s", tc.name, status, out, tc.want, tc.code)
		}
	}
	if status, _ := h.do("POST", "/v1/me/link-nonces", accessA, nil); status != 200 {
		t.Fatalf("nonce: %d", status)
	}
	if after := h.store.calls.Load(); after != before {
		t.Fatalf("bad links and nonces made %d storage calls", after-before)
	}
}
