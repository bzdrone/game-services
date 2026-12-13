// Command gsclient exercises the services from the command line.
//
//	gsclient [-url URL] [-state FILE] create | me | refresh | rename NAME | delete
//	gsclient [-url URL] [-state FILE] result BOARD RULESET SCORE | board FILE_URL
//	gsclient [-url URL] [-state FILE] link-nonce | link-google NONCE < ID_TOKEN_FILE
//
// result posts the saved player's own result, finished now; board prints a
// published board file.
//
// link-nonce prints a nonce and the Google client ID, for signing in to Google
// by hand; link-google sends the resulting ID token, read from standard input
// so it stays out of shell history. If the Google account is linked to
// another player, link-google saves that player's credentials and moves the
// previous ones to FILE.previous.
//
// The state file holds the refresh token, which is a bearer credential: anyone
// with the file can act as the player.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gameservices/internal/pow"
)

type state struct {
	URL          string `json:"url"`
	PlayerID     string `json:"player_id"`
	RefreshToken string `json:"refresh_token"`
	AccessToken  string `json:"access_token"`
}

type client struct {
	base      string
	statePath string
	http      *http.Client
}

func main() {
	base := flag.String("url", "http://127.0.0.1:8080", "service base URL")
	statePath := flag.String("state", filepath.Join("out", "gsclient-state.json"), "credentials file")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: gsclient [-url URL] [-state FILE] create | me | refresh | rename NAME | delete")
		fmt.Fprintln(os.Stderr, "       gsclient [-url URL] [-state FILE] result BOARD RULESET SCORE | board FILE_URL")
		fmt.Fprintln(os.Stderr, "       gsclient [-url URL] [-state FILE] link-nonce | link-google NONCE < ID_TOKEN_FILE")
		flag.PrintDefaults()
	}
	flag.Parse()
	c := &client{base: *base, statePath: *statePath, http: &http.Client{Timeout: 15 * time.Second}}

	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	var err error
	switch args[0] {
	case "create":
		err = c.create()
	case "me":
		err = c.me()
	case "refresh":
		err = c.refresh()
	case "rename":
		if len(args) != 2 {
			flag.Usage()
			os.Exit(2)
		}
		err = c.rename(args[1])
	case "delete":
		err = c.delete()
	case "result":
		if len(args) != 4 {
			flag.Usage()
			os.Exit(2)
		}
		err = c.result(args[1], args[2], args[3])
	case "board":
		if len(args) != 2 {
			flag.Usage()
			os.Exit(2)
		}
		err = c.board(args[1])
	case "link-nonce":
		err = c.linkNonce()
	case "link-google":
		if len(args) != 2 {
			flag.Usage()
			os.Exit(2)
		}
		err = c.linkGoogle(args[1], os.Stdin)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func (c *client) create() error {
	var ch struct {
		Challenge  string `json:"challenge"`
		Difficulty int    `json:"difficulty"`
	}
	if _, err := c.call(http.MethodGet, "/v1/challenges", "", nil, &ch); err != nil {
		return err
	}
	start := time.Now()
	nonce := pow.Solve(ch.Challenge, ch.Difficulty)
	fmt.Printf("solved challenge at difficulty %d in %s\n", ch.Difficulty, time.Since(start).Round(time.Millisecond))

	var created struct {
		PlayerID     string `json:"player_id"`
		DisplayName  string `json:"display_name"`
		RefreshToken string `json:"refresh_token"`
		AccessToken  string `json:"access_token"`
	}
	body := map[string]any{"challenge": ch.Challenge, "nonce": nonce}
	if _, err := c.call(http.MethodPost, "/v1/players", "", body, &created); err != nil {
		return err
	}
	if err := c.save(state{URL: c.base, PlayerID: created.PlayerID, RefreshToken: created.RefreshToken, AccessToken: created.AccessToken}); err != nil {
		return err
	}
	fmt.Printf("created %s (%s); credentials saved to %s\n", created.PlayerID, created.DisplayName, c.statePath)
	return nil
}

func (c *client) me() error {
	var me map[string]any
	if err := c.authed(http.MethodGet, "/v1/me", nil, &me); err != nil {
		return err
	}
	return printJSON(me)
}

func (c *client) refresh() error {
	st, err := c.load()
	if err != nil {
		return err
	}
	if err := c.refreshAccess(&st); err != nil {
		return err
	}
	fmt.Println("access token refreshed")
	return nil
}

func (c *client) rename(name string) error {
	var out map[string]any
	if err := c.authed(http.MethodPut, "/v1/me/display-name", map[string]any{"display_name": name}, &out); err != nil {
		return err
	}
	return printJSON(out)
}

func (c *client) delete() error {
	if err := c.authed(http.MethodDelete, "/v1/me", nil, nil); err != nil {
		return err
	}
	if err := os.Remove(c.statePath); err != nil {
		return err
	}
	fmt.Println("player deleted; credentials file removed")
	return nil
}

func (c *client) result(board, ruleset, score string) error {
	n, err := strconv.ParseInt(score, 10, 64)
	if err != nil {
		return fmt.Errorf("score %q is not a whole number", score)
	}
	body := map[string]any{
		"board": board, "ruleset": ruleset, "score": n,
		"finished_at": time.Now().UTC().Format(time.RFC3339),
	}
	var out map[string]any
	if err := c.authed(http.MethodPost, "/v1/results", body, &out); err != nil {
		return err
	}
	return printJSON(out)
}

func (c *client) linkNonce() error {
	var out map[string]any
	if err := c.authed(http.MethodPost, "/v1/me/link-nonces", nil, &out); err != nil {
		return err
	}
	return printJSON(out)
}

func (c *client) linkGoogle(nonce string, idToken io.Reader) error {
	raw, err := io.ReadAll(io.LimitReader(idToken, 8192))
	if err != nil {
		return err
	}
	var out struct {
		Result       string `json:"result"`
		PlayerID     string `json:"player_id"`
		DisplayName  string `json:"display_name"`
		RefreshToken string `json:"refresh_token"`
		AccessToken  string `json:"access_token"`
	}
	body := map[string]any{"id_token": strings.TrimSpace(string(raw)), "nonce": nonce}
	if err := c.authed(http.MethodPost, "/v1/me/links/google", body, &out); err != nil {
		return err
	}
	if out.Result != "switched" {
		fmt.Println("linked")
		return nil
	}
	previous, err := c.load()
	if err != nil {
		return err
	}
	if err := os.Rename(c.statePath, c.statePath+".previous"); err != nil {
		return err
	}
	if err := c.save(state{URL: c.base, PlayerID: out.PlayerID, RefreshToken: out.RefreshToken, AccessToken: out.AccessToken}); err != nil {
		return err
	}
	fmt.Printf("switched to %s (%s); %s's credentials moved to %s.previous\n", out.PlayerID, out.DisplayName, previous.PlayerID, c.statePath)
	return nil
}

// board prints a published board file. It needs no credentials.
func (c *client) board(fileURL string) error {
	resp, err := c.http.Get(fileURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", fileURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}

// authed makes a request with the saved access token, refreshing it once if
// the service rejects it as expired.
func (c *client) authed(method, path string, body, out any) error {
	st, err := c.load()
	if err != nil {
		return err
	}
	status, err := c.call(method, path, st.AccessToken, body, out)
	if status != http.StatusUnauthorized {
		return err
	}
	if err := c.refreshAccess(&st); err != nil {
		return err
	}
	_, err = c.call(method, path, st.AccessToken, body, out)
	return err
}

func (c *client) refreshAccess(st *state) error {
	var resp struct {
		AccessToken string `json:"access_token"`
	}
	if _, err := c.call(http.MethodPost, "/v1/sessions", "", map[string]any{"refresh_token": st.RefreshToken}, &resp); err != nil {
		return err
	}
	st.AccessToken = resp.AccessToken
	return c.save(*st)
}

// call sends a request and decodes a JSON response into out. It returns the
// HTTP status, and an error for any non-2xx response.
func (c *client) call(method, path, accessToken string, body, out any) (int, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+accessToken)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error.Code != "" {
			return resp.StatusCode, fmt.Errorf("%s %s: %d %s: %s", method, path, resp.StatusCode, e.Error.Code, e.Error.Message)
		}
		return resp.StatusCode, fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if out != nil && len(data) > 0 {
		return resp.StatusCode, json.Unmarshal(data, out)
	}
	return resp.StatusCode, nil
}

func (c *client) load() (state, error) {
	data, err := os.ReadFile(c.statePath)
	if errors.Is(err, os.ErrNotExist) {
		return state{}, fmt.Errorf("no credentials at %s; run create first", c.statePath)
	}
	if err != nil {
		return state{}, err
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return state{}, err
	}
	if st.URL != c.base {
		return state{}, fmt.Errorf("credentials in %s are for %s, not %s", c.statePath, st.URL, c.base)
	}
	return st, nil
}

func (c *client) save(st state) error {
	if err := os.MkdirAll(filepath.Dir(c.statePath), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(c.statePath, data, 0o600)
}

func printJSON(v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
