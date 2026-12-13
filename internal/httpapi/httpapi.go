// Package httpapi exposes the services over HTTP. Handlers are ordinary
// net/http handlers, so the same code serves Lambda and the local server.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gameservices/internal/leaderboards"
	"gameservices/internal/login"
	"gameservices/internal/pow"
	"gameservices/internal/tokens"
)

// MaxBodyBytes is the largest request body accepted. Larger bodies are
// rejected before parsing.
const MaxBodyBytes = 4096

type api struct {
	svc      *login.Service
	boards   *leaderboards.Service
	verifier *tokens.Verifier
}

// New returns the API handler.
func New(svc *login.Service, boards *leaderboards.Service, verifier *tokens.Verifier) http.Handler {
	a := &api{svc: svc, boards: boards, verifier: verifier}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/challenges", a.getChallenge)
	mux.HandleFunc("POST /v1/players", a.createPlayer)
	mux.HandleFunc("POST /v1/sessions", a.createSession)
	mux.HandleFunc("GET /v1/me", a.requirePlayer(a.getMe))
	mux.HandleFunc("PUT /v1/me/display-name", a.requirePlayer(a.putDisplayName))
	mux.HandleFunc("DELETE /v1/me", a.requirePlayer(a.deleteMe))
	mux.HandleFunc("POST /v1/me/link-nonces", a.requirePlayer(a.postLinkNonce))
	mux.HandleFunc("POST /v1/me/links/google", a.requirePlayer(a.postGoogleLink))
	mux.HandleFunc("POST /v1/results", a.requirePlayer(a.postResult))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
	})
	return limitBody(mux)
}

// limitBody rejects oversized bodies before any handler runs.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > MaxBodyBytes {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type playerIDKey struct{}

// requirePlayer checks the bearer access token. On AWS, API Gateway's JWT
// authorizer has already rejected bad tokens; checking again is cheap and
// keeps the local server and tests honest.
func (a *api) requirePlayer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		tok, ok := strings.CutPrefix(auth, "Bearer ")
		if !ok || tok == "" {
			writeError(w, http.StatusUnauthorized, "missing_token", "an access token is required")
			return
		}
		playerID, err := a.verifier.VerifyAccessToken(tok)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid_token", "the access token is invalid or expired")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), playerIDKey{}, playerID)))
	}
}

func playerIDFrom(r *http.Request) string {
	id, _ := r.Context().Value(playerIDKey{}).(string)
	return id
}

func (a *api) getChallenge(w http.ResponseWriter, r *http.Request) {
	c, err := a.svc.IssueChallenge()
	if err != nil {
		writeInternal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge":  c.Value,
		"difficulty": c.Difficulty,
		"expires_at": c.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (a *api) createPlayer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Challenge string `json:"challenge"`
		Nonce     uint64 `json:"nonce"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	p, err := a.svc.CreatePlayer(r.Context(), req.Challenge, req.Nonce)
	switch {
	case errors.Is(err, pow.ErrInvalidChallenge):
		writeError(w, http.StatusBadRequest, "invalid_challenge", "the challenge is not valid")
	case errors.Is(err, pow.ErrChallengeExpired):
		writeError(w, http.StatusBadRequest, "challenge_expired", "the challenge has expired; request a new one")
	case errors.Is(err, pow.ErrDifficultyTooLow):
		writeError(w, http.StatusBadRequest, "difficulty_raised", "the required difficulty has increased; request a new challenge")
	case errors.Is(err, pow.ErrInsufficientWork):
		writeError(w, http.StatusBadRequest, "insufficient_work", "the nonce does not solve the challenge")
	case errors.Is(err, login.ErrChallengeUsed):
		writeError(w, http.StatusConflict, "challenge_used", "this challenge has already been used")
	case err != nil:
		writeInternal(w, err)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{
			"player_id":     p.PlayerID,
			"display_name":  p.DisplayName,
			"refresh_token": p.RefreshToken,
			"access_token":  p.Access.Token,
			"expires_in":    secondsUntil(p.Access.ExpiresAt),
		})
	}
}

func (a *api) createSession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	at, err := a.svc.RefreshSession(r.Context(), req.RefreshToken)
	switch {
	case errors.Is(err, tokens.ErrInvalidRefreshToken):
		writeError(w, http.StatusUnauthorized, "invalid_refresh_token", "the refresh token is invalid or revoked")
	case err != nil:
		writeInternal(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": at.Token,
			"expires_in":   secondsUntil(at.ExpiresAt),
		})
	}
}

func (a *api) getMe(w http.ResponseWriter, r *http.Request) {
	p, err := a.svc.LoadProfile(r.Context(), playerIDFrom(r))
	switch {
	case errors.Is(err, login.ErrPlayerNotFound):
		writeError(w, http.StatusNotFound, "player_not_found", "the player does not exist")
	case err != nil:
		writeInternal(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"player_id":    p.ID,
			"display_name": p.DisplayName,
			"created_at":   p.CreatedAt.UTC().Format(time.RFC3339),
			"linked":       p.Linked,
		})
	}
}

func (a *api) putDisplayName(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DisplayName string `json:"display_name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	err := a.svc.RenamePlayer(r.Context(), playerIDFrom(r), req.DisplayName)
	switch {
	case errors.Is(err, login.ErrInvalidDisplayName):
		writeError(w, http.StatusBadRequest, "invalid_display_name", err.Error())
	case errors.Is(err, login.ErrPlayerNotFound):
		writeError(w, http.StatusNotFound, "player_not_found", "the player does not exist")
	case err != nil:
		writeInternal(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"display_name": req.DisplayName})
	}
}

// deleteMe removes the player's leaderboard entries first, so a failure
// part-way leaves the player able to retry the delete.
func (a *api) deleteMe(w http.ResponseWriter, r *http.Request) {
	id := playerIDFrom(r)
	if err := a.boards.RemovePlayer(r.Context(), id); err != nil {
		writeInternal(w, err)
		return
	}
	if err := a.svc.DeletePlayer(r.Context(), id); err != nil {
		writeInternal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) postLinkNonce(w http.ResponseWriter, r *http.Request) {
	n, err := a.svc.IssueLinkNonce(playerIDFrom(r))
	switch {
	case errors.Is(err, login.ErrLinkingUnavailable):
		writeLinkingUnavailable(w)
	case err != nil:
		writeInternal(w, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"nonce":            n.Nonce,
			"google_client_id": n.GoogleClientID,
			"expires_in":       secondsUntil(n.ExpiresAt),
		})
	}
}

// postGoogleLink links the caller to a Google account, or signs in as the
// player already linked to it.
func (a *api) postGoogleLink(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDToken string `json:"id_token"`
		Nonce   string `json:"nonce"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	out, err := a.svc.LinkGoogle(r.Context(), playerIDFrom(r), req.IDToken, req.Nonce)
	switch {
	case errors.Is(err, login.ErrLinkingUnavailable):
		writeLinkingUnavailable(w)
	case errors.Is(err, login.ErrInvalidLink):
		writeError(w, http.StatusUnauthorized, "invalid_link", "the ID token or link nonce is invalid or expired")
	case errors.Is(err, login.ErrProviderUnavailable):
		writeError(w, http.StatusServiceUnavailable, "provider_unavailable", "Google could not be reached; try again later")
	case errors.Is(err, login.ErrAlreadyLinked):
		writeError(w, http.StatusConflict, "already_linked", "this player is linked to another Google account")
	case errors.Is(err, login.ErrLinkConflict):
		writeError(w, http.StatusConflict, "link_conflict", "the link changed during the request; try again")
	case errors.Is(err, login.ErrPlayerBanned):
		writeError(w, http.StatusForbidden, "player_banned", "the player linked to this Google account is banned")
	case errors.Is(err, login.ErrPlayerNotFound):
		writeError(w, http.StatusNotFound, "player_not_found", "the player does not exist")
	case err != nil:
		writeInternal(w, err)
	case out.Switched:
		writeJSON(w, http.StatusOK, map[string]any{
			"result":        "switched",
			"player_id":     out.Player.PlayerID,
			"display_name":  out.Player.DisplayName,
			"refresh_token": out.Player.RefreshToken,
			"access_token":  out.Player.Access.Token,
			"expires_in":    secondsUntil(out.Player.Access.ExpiresAt),
		})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"result": "linked"})
	}
}

func writeLinkingUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "linking_unavailable", "account linking is not configured on this server")
}

// postResult posts the signed-in player's own result for a finished run.
func (a *api) postResult(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Board      string          `json:"board"`
		Ruleset    string          `json:"ruleset"`
		Score      json.RawMessage `json:"score"`
		FinishedAt *string         `json:"finished_at"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Board == "" || req.Ruleset == "" || len(req.Score) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_json", "board, ruleset and score are required")
		return
	}
	// Only a bare whole number: not a string, a fraction or an exponent.
	score, err := strconv.ParseInt(string(req.Score), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_score", "the score must be a whole number")
		return
	}
	result := leaderboards.Result{Board: req.Board, Ruleset: req.Ruleset, Score: score}
	if req.FinishedAt != nil {
		// An unreadable device time is treated as unknown, never refused.
		if t, err := time.Parse(time.RFC3339, *req.FinishedAt); err == nil {
			result.FinishedAt = t
		}
	}
	out, err := a.boards.PostResult(r.Context(), playerIDFrom(r), result)
	switch {
	case errors.Is(err, leaderboards.ErrUnknownBoard):
		writeError(w, http.StatusBadRequest, "unknown_board", "no open board has that ID and ruleset")
	case errors.Is(err, leaderboards.ErrInvalidScore):
		writeError(w, http.StatusBadRequest, "invalid_score", "the score is outside the board's bounds")
	case errors.Is(err, leaderboards.ErrPlayerNotFound):
		writeError(w, http.StatusNotFound, "player_not_found", "the player does not exist")
	case err != nil:
		writeInternal(w, err)
	default:
		var rank any
		if out.Rank > 0 {
			rank = out.Rank
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"improved":   out.Improved,
			"best_score": out.BestScore,
			"rank":       rank,
			"board_url":  out.BoardURL,
		})
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid_json", "the request body is not valid JSON for this route")
		}
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// writeInternal logs the cause without request details, which may hold tokens.
func writeInternal(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}

func secondsUntil(t time.Time) int {
	return int(time.Until(t).Round(time.Second).Seconds())
}
