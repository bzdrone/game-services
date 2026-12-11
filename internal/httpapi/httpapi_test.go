package httpapi_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gameservices/internal/app"
	"gameservices/internal/pow"
	"gameservices/internal/store"
)

// countingStore counts storage calls, to check that bad requests are
// rejected before reaching the database.
type countingStore struct {
	store.Store
	calls atomic.Int64
}

func (c *countingStore) CreatePlayer(ctx context.Context, p store.Player, r store.RefreshRecord) error {
	c.calls.Add(1)
	return c.Store.CreatePlayer(ctx, p, r)
}
func (c *countingStore) LoadPlayer(ctx context.Context, id string) (store.Player, error) {
	c.calls.Add(1)
	return c.Store.LoadPlayer(ctx, id)
}
func (c *countingStore) LoadRefreshToken(ctx context.Context, p, t string) (store.RefreshRecord, error) {
	c.calls.Add(1)
	return c.Store.LoadRefreshToken(ctx, p, t)
}

type harness struct {
	t     *testing.T
	srv   *httptest.Server
	store *countingStore
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	macKey := make([]byte, 32)
	_, _ = rand.Read(macKey)
	st := &countingStore{Store: store.NewMemory()}
	built, err := app.Build(app.Settings{
		Issuer: "http://test.invalid", SigningKey: key, SigningKeyID: "k1",
		MACKey: macKey, PowDifficulty: pow.Fixed(8), Store: st,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(built.Handler)
	t.Cleanup(srv.Close)
	return &harness{t: t, srv: srv, store: st}
}

func (h *harness) do(method, path, token string, body any) (int, map[string]any) {
	h.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (h *harness) createPlayer() map[string]any {
	h.t.Helper()
	status, ch := h.do("GET", "/v1/challenges", "", nil)
	if status != 200 {
		h.t.Fatalf("challenge: %d %v", status, ch)
	}
	c := ch["challenge"].(string)
	nonce := pow.Solve(c, int(ch["difficulty"].(float64)))
	status, created := h.do("POST", "/v1/players", "", map[string]any{"challenge": c, "nonce": nonce})
	if status != 201 {
		h.t.Fatalf("create: %d %v", status, created)
	}
	return created
}

func TestFullFlow(t *testing.T) {
	h := newHarness(t)
	created := h.createPlayer()
	access := created["access_token"].(string)
	refresh := created["refresh_token"].(string)
	id := created["player_id"].(string)

	status, me := h.do("GET", "/v1/me", access, nil)
	if status != 200 || me["player_id"] != id || me["display_name"] != created["display_name"] {
		t.Fatalf("me: %d %v", status, me)
	}

	status, sess := h.do("POST", "/v1/sessions", "", map[string]any{"refresh_token": refresh})
	if status != 200 || sess["access_token"] == "" {
		t.Fatalf("refresh: %d %v", status, sess)
	}
	access = sess["access_token"].(string)

	status, out := h.do("PUT", "/v1/me/display-name", access, map[string]any{"display_name": "Night Owl"})
	if status != 200 {
		t.Fatalf("rename: %d %v", status, out)
	}
	_, me = h.do("GET", "/v1/me", access, nil)
	if me["display_name"] != "Night Owl" {
		t.Fatalf("rename not applied: %v", me)
	}

	status, out = h.do("PUT", "/v1/me/display-name", access, map[string]any{"display_name": "x"})
	if status != 400 {
		t.Fatalf("invalid rename: %d %v", status, out)
	}

	if status, _ := h.do("DELETE", "/v1/me", access, nil); status != 204 {
		t.Fatalf("delete: %d", status)
	}
	if status, _ := h.do("GET", "/v1/me", access, nil); status != 404 {
		t.Fatalf("me after delete: %d", status)
	}
	if status, _ := h.do("POST", "/v1/sessions", "", map[string]any{"refresh_token": refresh}); status != 401 {
		t.Fatalf("refresh after delete: %d", status)
	}
}

func TestReplayedChallengeCreatesOnePlayer(t *testing.T) {
	h := newHarness(t)
	_, ch := h.do("GET", "/v1/challenges", "", nil)
	c := ch["challenge"].(string)
	nonce := pow.Solve(c, int(ch["difficulty"].(float64)))
	body := map[string]any{"challenge": c, "nonce": nonce}
	if status, _ := h.do("POST", "/v1/players", "", body); status != 201 {
		t.Fatalf("first: %d", status)
	}
	if status, out := h.do("POST", "/v1/players", "", body); status != 409 {
		t.Fatalf("replay: %d %v", status, out)
	}
}

func TestBadRequestsNeverReachStorage(t *testing.T) {
	h := newHarness(t)
	created := h.createPlayer()
	refresh := created["refresh_token"].(string)
	before := h.store.calls.Load()

	cases := []struct {
		name, method, path, token string
		body                      any
		want                      int
	}{
		{"forged challenge", "POST", "/v1/players", "", map[string]any{"challenge": "1.8.abc.def", "nonce": 1}, 400},
		{"unsolved challenge", "POST", "/v1/players", "", nil, 400},
		{"forged refresh token", "POST", "/v1/sessions", "", map[string]any{"refresh_token": strings.Replace(refresh, ".", "x.", 1)}, 401},
		{"garbage refresh token", "POST", "/v1/sessions", "", map[string]any{"refresh_token": "nope"}, 401},
		{"missing access token", "GET", "/v1/me", "", nil, 401},
		{"forged access token", "GET", "/v1/me", "eyJhbGciOiJub25lIn0.e30.", nil, 401},
		{"unknown field", "POST", "/v1/sessions", "", map[string]any{"refresh_token": refresh, "extra": 1}, 400},
	}
	for _, tc := range cases {
		body := tc.body
		if tc.name == "unsolved challenge" {
			_, ch := h.do("GET", "/v1/challenges", "", nil)
			c := ch["challenge"].(string)
			nonce := uint64(0)
			for pow.HasEnoughWork(c, nonce, 8) {
				nonce++
			}
			body = map[string]any{"challenge": c, "nonce": nonce}
		}
		if status, out := h.do(tc.method, tc.path, tc.token, body); status != tc.want {
			t.Errorf("%s: got %d %v, want %d", tc.name, status, out, tc.want)
		}
	}
	if after := h.store.calls.Load(); after != before {
		t.Fatalf("bad requests made %d storage calls", after-before)
	}
}

func TestOversizedBodyRejected(t *testing.T) {
	h := newHarness(t)
	big := map[string]any{"refresh_token": strings.Repeat("a", 5000)}
	if status, _ := h.do("POST", "/v1/sessions", "", big); status != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d", status)
	}
}

func TestChallengeExpiresQuickly(t *testing.T) {
	h := newHarness(t)
	_, ch := h.do("GET", "/v1/challenges", "", nil)
	exp, err := time.Parse(time.RFC3339, ch["expires_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(exp); d <= 0 || d > 3*time.Minute {
		t.Fatalf("challenge lifetime %s", d)
	}
}
