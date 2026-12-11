// Package httpapi exposes the login service over HTTP. Handlers are ordinary
// net/http handlers, so the same code serves Lambda and the local server.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"gameservices/internal/login"
	"gameservices/internal/pow"
	"gameservices/internal/tokens"
)

// MaxBodyBytes is the largest request body accepted. Larger bodies are
// rejected before parsing.
const MaxBodyBytes = 4096

type api struct {
	svc      *login.Service
	verifier *tokens.Verifier
}

// New returns the API handler.
func New(svc *login.Service, verifier *tokens.Verifier) http.Handler {
	a := &api{svc: svc, verifier: verifier}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/challenges", a.getChallenge)
	mux.HandleFunc("POST /v1/players", a.createPlayer)
	mux.HandleFunc("POST /v1/sessions", a.createSession)
	mux.HandleFunc("GET /v1/me", a.requirePlayer(a.getMe))
	mux.HandleFunc("PUT /v1/me/display-name", a.requirePlayer(a.putDisplayName))
	mux.HandleFunc("DELETE /v1/me", a.requirePlayer(a.deleteMe))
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
	p, err := a.svc.LoadPlayer(r.Context(), playerIDFrom(r))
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

func (a *api) deleteMe(w http.ResponseWriter, r *http.Request) {
	if err := a.svc.DeletePlayer(r.Context(), playerIDFrom(r)); err != nil {
		writeInternal(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
