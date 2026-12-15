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
	"gameservices/internal/boardfiles"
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
func (c *countingStore) LoadLinks(ctx context.Context, p string) ([]store.Link, error) {
	c.calls.Add(1)
	return c.Store.LoadLinks(ctx, p)
}
func (c *countingStore) LoadLinkedPlayer(ctx context.Context, provider, subject string) (string, error) {
	c.calls.Add(1)
	return c.Store.LoadLinkedPlayer(ctx, provider, subject)
}
func (c *countingStore) CreateLink(ctx context.Context, l store.Link, exp time.Time) error {
	c.calls.Add(1)
	return c.Store.CreateLink(ctx, l, exp)
}

// countingBoards counts leaderboard storage calls.
type countingBoards struct {
	store.Leaderboard
	calls atomic.Int64
}

func (c *countingBoards) LoadBest(ctx context.Context, b, p string) (store.BoardEntry, error) {
	c.calls.Add(1)
	return c.Leaderboard.LoadBest(ctx, b, p)
}
func (c *countingBoards) SaveBest(ctx context.Context, b string, e store.BoardEntry, prev *store.BoardEntry) error {
	c.calls.Add(1)
	return c.Leaderboard.SaveBest(ctx, b, e, prev)
}
func (c *countingBoards) LoadTop(ctx context.Context, b string) (store.TopList, error) {
	c.calls.Add(1)
	return c.Leaderboard.LoadTop(ctx, b)
}

// countingServers counts server storage calls.
type countingServers struct {
	store.Servers
	calls atomic.Int64
}

func (c *countingServers) LoadServerByEndpoint(ctx context.Context, service, endpointKey string) (store.Server, error) {
	c.calls.Add(1)
	return c.Servers.LoadServerByEndpoint(ctx, service, endpointKey)
}
func (c *countingServers) LoadServerByID(ctx context.Context, serverID string) (store.Server, error) {
	c.calls.Add(1)
	return c.Servers.LoadServerByID(ctx, serverID)
}
func (c *countingServers) SaveServer(ctx context.Context, s store.Server, previousID string, now time.Time) error {
	c.calls.Add(1)
	return c.Servers.SaveServer(ctx, s, previousID, now)
}
func (c *countingServers) UpdateServerWANPort(ctx context.Context, s store.Server, now time.Time) error {
	c.calls.Add(1)
	return c.Servers.UpdateServerWANPort(ctx, s, now)
}
func (c *countingServers) ListServiceServers(ctx context.Context, service string, limit int) ([]store.Server, error) {
	c.calls.Add(1)
	return c.Servers.ListServiceServers(ctx, service, limit)
}
func (c *countingServers) ListPlayerServers(ctx context.Context, playerID string) ([]store.ServerRef, error) {
	c.calls.Add(1)
	return c.Servers.ListPlayerServers(ctx, playerID)
}
func (c *countingServers) DeleteServer(ctx context.Context, ref store.ServerRef) error {
	c.calls.Add(1)
	return c.Servers.DeleteServer(ctx, ref)
}

type harness struct {
	t       *testing.T
	srv     *httptest.Server
	handler http.Handler
	store   *countingStore
	boards  *countingBoards
	servers *countingServers
	files   *boardfiles.Memory
}

// newHarness builds the API on in-memory storage. configure, if given, can
// change the settings, such as to turn on Google linking.
func newHarness(t *testing.T, configure ...func(*app.Settings)) *harness {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	macKey := make([]byte, 32)
	_, _ = rand.Read(macKey)
	st := &countingStore{Store: store.NewMemory()}
	boards := &countingBoards{Leaderboard: store.NewMemoryLeaderboard()}
	srvs := &countingServers{Servers: store.NewMemoryServers()}
	files := boardfiles.NewMemory()
	settings := app.Settings{
		Issuer: "http://test.invalid", SigningKey: key, SigningKeyID: "k1",
		MACKey: macKey, PowDifficulty: pow.Fixed(8), Store: st,
		Leaderboard: boards, BoardFiles: files, BoardURL: "https://boards.test",
		Servers: srvs,
	}
	for _, f := range configure {
		f(&settings)
	}
	built, err := app.Build(settings)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(built.Handler)
	t.Cleanup(srv.Close)
	return &harness{t: t, srv: srv, handler: built.Handler, store: st, boards: boards, servers: srvs, files: files}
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

// doRaw sends a body exactly as given.
func (h *harness) doRaw(method, path, token, body string) (int, map[string]any) {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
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

func TestResultFlow(t *testing.T) {
	h := newHarness(t)
	a := h.createPlayer()
	b := h.createPlayer()
	tokenA, tokenB := a["access_token"].(string), b["access_token"].(string)
	result := func(score int) map[string]any {
		return map[string]any{"board": "time-to-spare", "ruleset": "1", "score": score, "finished_at": "2026-12-11T17:02:41Z"}
	}

	status, out := h.do("POST", "/v1/results", tokenA, result(426))
	if status != 200 || out["improved"] != true || out["best_score"] != 426.0 || out["rank"] != 1.0 ||
		out["board_url"] != "https://boards.test/time-to-spare/1.json" {
		t.Fatalf("first result: %d %v", status, out)
	}
	// A retry of the same result changes nothing.
	if status, out := h.do("POST", "/v1/results", tokenA, result(426)); status != 200 || out["improved"] != false || out["rank"] != 1.0 {
		t.Fatalf("retried result: %d %v", status, out)
	}
	// A finish time late in the evening west of UTC keeps the player's date.
	c := h.createPlayer()
	late := map[string]any{"board": "time-to-spare", "ruleset": "1", "score": 1, "finished_at": "2026-12-11T23:30:00-08:00"}
	if status, out := h.do("POST", "/v1/results", c["access_token"].(string), late); status != 200 {
		t.Fatalf("late result: %d %v", status, out)
	}
	// No finish time is fine.
	if status, out := h.do("POST", "/v1/results", tokenB, map[string]any{"board": "time-to-spare", "ruleset": "1", "score": 500}); status != 200 || out["rank"] != 1.0 {
		t.Fatalf("second player: %d %v", status, out)
	}

	var file struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(h.files.File("time-to-spare/1.json"), &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Entries) != 3 || file.Entries[2]["finished_on"] != "2026-12-11" {
		t.Fatalf("late entry's date: %v", file.Entries)
	}
	if file.Entries[1]["player_id"] != a["player_id"] ||
		file.Entries[1]["display_name"] != a["display_name"] || file.Entries[1]["finished_on"] != "2026-12-11" {
		t.Fatalf("published file: %v", file.Entries)
	}
	if _, ok := file.Entries[0]["finished_on"]; ok {
		t.Fatalf("finish date published without a finish time: %v", file.Entries[0])
	}

	// Deleting a player removes their entry from the board.
	if status, _ := h.do("DELETE", "/v1/me", tokenB, nil); status != 204 {
		t.Fatalf("delete: %d", status)
	}
	_ = json.Unmarshal(h.files.File("time-to-spare/1.json"), &file)
	if len(file.Entries) != 2 || file.Entries[0]["player_id"] != a["player_id"] {
		t.Fatalf("file after delete: %v", file.Entries)
	}
	// The deleted player's access token still verifies, but posting fails.
	if status, out := h.do("POST", "/v1/results", tokenB, result(600)); status != 404 || out["error"].(map[string]any)["code"] != "player_not_found" {
		t.Fatalf("deleted player's result: %d %v", status, out)
	}
}

func TestBadResultsNeverReachStorage(t *testing.T) {
	h := newHarness(t)
	token := h.createPlayer()["access_token"].(string)
	before := h.store.calls.Load() + h.boards.calls.Load()

	cases := []struct {
		name, token, body, code string
		want                    int
	}{
		{"missing token", "", `{"board":"time-to-spare","ruleset":"1","score":1}`, "missing_token", 401},
		{"unknown board", token, `{"board":"nope","ruleset":"1","score":1}`, "unknown_board", 400},
		{"old ruleset", token, `{"board":"time-to-spare","ruleset":"0","score":1}`, "unknown_board", 400},
		{"score too high", token, `{"board":"time-to-spare","ruleset":"1","score":99999999}`, "invalid_score", 400},
		{"score just above the maximum", token, `{"board":"time-to-spare","ruleset":"1","score":836001}`, "invalid_score", 400},
		{"negative score", token, `{"board":"time-to-spare","ruleset":"1","score":-1}`, "invalid_score", 400},
		{"fractional score", token, `{"board":"time-to-spare","ruleset":"1","score":4.5}`, "invalid_score", 400},
		{"exponent score", token, `{"board":"time-to-spare","ruleset":"1","score":4e2}`, "invalid_score", 400},
		{"string score", token, `{"board":"time-to-spare","ruleset":"1","score":"426"}`, "invalid_score", 400},
		{"null score", token, `{"board":"time-to-spare","ruleset":"1","score":null}`, "invalid_score", 400},
		{"missing score", token, `{"board":"time-to-spare","ruleset":"1"}`, "invalid_json", 400},
		{"unknown field", token, `{"board":"time-to-spare","ruleset":"1","score":1,"splits":[]}`, "invalid_json", 400},
		{"not JSON", token, `score=1`, "invalid_json", 400},
		{"oversized", token, `{"board":"` + strings.Repeat("a", 5000) + `","ruleset":"1","score":1}`, "body_too_large", 413},
	}
	for _, tc := range cases {
		status, out := h.doRaw("POST", "/v1/results", tc.token, tc.body)
		code, _ := out["error"].(map[string]any)["code"].(string)
		if status != tc.want || code != tc.code {
			t.Errorf("%s: got %d %q, want %d %q", tc.name, status, code, tc.want, tc.code)
		}
	}
	if after := h.store.calls.Load() + h.boards.calls.Load(); after != before {
		t.Fatalf("bad results made %d storage calls", after-before)
	}
}

func TestUnreadableFinishTimeIsNotRefused(t *testing.T) {
	h := newHarness(t)
	token := h.createPlayer()["access_token"].(string)
	status, out := h.doRaw("POST", "/v1/results", token, `{"board":"time-to-spare","ruleset":"1","score":7,"finished_at":"yesterday"}`)
	if status != 200 || out["improved"] != true {
		t.Fatalf("got %d %v", status, out)
	}
}

// Time to Spare's highest score, a finish with an hour banked, is accepted.
func TestResultAtMaximum(t *testing.T) {
	h := newHarness(t)
	p := h.createPlayer()
	best := map[string]any{"board": "time-to-spare", "ruleset": "1", "score": 836000}
	if status, out := h.do("POST", "/v1/results", p["access_token"].(string), best); status != 200 || out["best_score"] != 836000.0 {
		t.Fatalf("maximum score: %d %v", status, out)
	}
}
