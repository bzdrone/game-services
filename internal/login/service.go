// Package login implements guest identity: creating players, issuing
// access tokens, and managing the player's own record.
package login

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"strings"
	"time"

	"gameservices/internal/pow"
	"gameservices/internal/store"
	"gameservices/internal/tokens"
)

var (
	// ErrInvalidDisplayName means a display name breaks the naming rules.
	// Its text is shown to players, so it has no package prefix.
	ErrInvalidDisplayName = errors.New("invalid display name")
	// ErrChallengeUsed means a solved challenge has already created a player.
	ErrChallengeUsed = errors.New("login: challenge already used")
	// ErrPlayerNotFound means the player does not exist.
	ErrPlayerNotFound = errors.New("login: player not found")
	// ErrPlayerBanned means the player may not get new access tokens.
	ErrPlayerBanned = errors.New("login: player banned")
)

// lastUsedInterval limits how often a refresh token's last-used time is
// written, so refreshing does not cost a database write every time.
const lastUsedInterval = 24 * time.Hour

// Service is the login service.
type Service struct {
	store      store.Store
	signer     *tokens.Signer
	refreshMAC *tokens.MAC
	challenges *pow.Issuer
	now        func() time.Time
}

// NewService returns a Service. now may be nil to use the system clock.
func NewService(st store.Store, signer *tokens.Signer, refreshMAC *tokens.MAC, challenges *pow.Issuer, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, signer: signer, refreshMAC: refreshMAC, challenges: challenges, now: now}
}

// AccessToken is an issued access token.
type AccessToken struct {
	Token     string
	ExpiresAt time.Time
}

// NewPlayer is the result of creating a guest.
type NewPlayer struct {
	PlayerID     string
	DisplayName  string
	RefreshToken string
	Access       AccessToken
}

// IssueChallenge returns a proof-of-work challenge for creating a guest.
func (s *Service) IssueChallenge() (pow.Challenge, error) {
	return s.challenges.IssueChallenge()
}

// CreatePlayer creates a guest from a solved challenge. The player ID comes
// from the challenge, so one challenge can create at most one player.
func (s *Service) CreatePlayer(ctx context.Context, challenge string, nonce uint64) (NewPlayer, error) {
	random, err := s.challenges.VerifySolution(challenge, nonce)
	if err != nil {
		return NewPlayer{}, err
	}
	playerID := "p_" + encodeID(random)
	tokenID, err := newID("r_")
	if err != nil {
		return NewPlayer{}, err
	}
	name, err := GenerateDisplayName()
	if err != nil {
		return NewPlayer{}, err
	}
	refresh, secretHash, err := tokens.NewRefreshToken(s.refreshMAC, playerID, tokenID)
	if err != nil {
		return NewPlayer{}, err
	}
	now := s.now().UTC()
	err = s.store.CreatePlayer(ctx,
		store.Player{ID: playerID, DisplayName: name, CreatedAt: now, Status: store.StatusActive},
		store.RefreshRecord{PlayerID: playerID, TokenID: tokenID, SecretHash: secretHash, CreatedAt: now, LastUsedAt: now},
	)
	if errors.Is(err, store.ErrExists) {
		return NewPlayer{}, ErrChallengeUsed
	}
	if err != nil {
		return NewPlayer{}, err
	}
	access, err := s.signAccessToken(playerID)
	if err != nil {
		return NewPlayer{}, err
	}
	return NewPlayer{PlayerID: playerID, DisplayName: name, RefreshToken: refresh, Access: access}, nil
}

// RefreshSession exchanges a refresh token for a new access token. Forged
// tokens are rejected before any storage access; a valid one costs one read.
// Banning a player deletes its refresh tokens, so no profile read is needed.
func (s *Service) RefreshSession(ctx context.Context, refreshToken string) (AccessToken, error) {
	parsed, err := tokens.ParseRefreshToken(s.refreshMAC, refreshToken)
	if err != nil {
		return AccessToken{}, err
	}
	rec, err := s.store.LoadRefreshToken(ctx, parsed.PlayerID, parsed.TokenID)
	if errors.Is(err, store.ErrNotFound) {
		return AccessToken{}, tokens.ErrInvalidRefreshToken
	}
	if err != nil {
		return AccessToken{}, err
	}
	if !tokens.IsSecretMatch(parsed.Secret, rec.SecretHash) {
		return AccessToken{}, tokens.ErrInvalidRefreshToken
	}
	now := s.now().UTC()
	if now.Sub(rec.LastUsedAt) >= lastUsedInterval {
		if err := s.store.MarkRefreshTokenUsed(ctx, rec.PlayerID, rec.TokenID, now); err != nil && !errors.Is(err, store.ErrNotFound) {
			return AccessToken{}, err
		}
	}
	return s.signAccessToken(rec.PlayerID)
}

// LoadPlayer returns the player's own record.
func (s *Service) LoadPlayer(ctx context.Context, playerID string) (store.Player, error) {
	p, err := s.store.LoadPlayer(ctx, playerID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Player{}, ErrPlayerNotFound
	}
	return p, err
}

// RenamePlayer changes the player's display name.
func (s *Service) RenamePlayer(ctx context.Context, playerID, name string) error {
	if err := ValidateDisplayName(name); err != nil {
		return err
	}
	err := s.store.SetDisplayName(ctx, playerID, name)
	if errors.Is(err, store.ErrNotFound) {
		return ErrPlayerNotFound
	}
	return err
}

// DeletePlayer deletes the player and all its refresh tokens.
func (s *Service) DeletePlayer(ctx context.Context, playerID string) error {
	return s.store.DeletePlayer(ctx, playerID)
}

func (s *Service) signAccessToken(playerID string) (AccessToken, error) {
	tok, exp, err := s.signer.SignAccessToken(playerID)
	if err != nil {
		return AccessToken{}, err
	}
	return AccessToken{Token: tok, ExpiresAt: exp}, nil
}

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func encodeID(b []byte) string { return strings.ToLower(idEncoding.EncodeToString(b)) }

func newID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + encodeID(b), nil
}
