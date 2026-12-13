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
	// ErrLinkingUnavailable means no identity provider is configured.
	ErrLinkingUnavailable = errors.New("login: linking unavailable")
	// ErrInvalidLink means the link nonce or the provider's ID token failed a check.
	ErrInvalidLink = errors.New("login: invalid link")
	// ErrAlreadyLinked means the player is linked to another account at the provider.
	ErrAlreadyLinked = errors.New("login: already linked to another account")
	// ErrProviderUnavailable means the provider's keys could not be fetched.
	ErrProviderUnavailable = errors.New("login: identity provider unavailable")
	// ErrLinkConflict means the link kept changing while it was being made.
	ErrLinkConflict = errors.New("login: link changed during the request")
)

// IDTokenVerifier checks an identity provider's ID tokens.
type IDTokenVerifier interface {
	// ClientID is the provider's public OAuth client ID for the game.
	ClientID() string
	// Verify returns the account ID of a valid token whose nonce claim is
	// nonce.
	Verify(ctx context.Context, token, nonce string) (string, error)
	// IsUnavailable reports whether err means the provider could not be
	// reached, rather than that the token is bad.
	IsUnavailable(err error) bool
}

const (
	// lastUsedInterval limits how often a refresh token's last-used time and
	// expiry are written, so refreshing does not cost a write every time.
	lastUsedInterval = 24 * time.Hour
	// LinkedIdleLimit is how long a linked player's refresh token works
	// unused. Each use pushes it back. Guest tokens never expire.
	LinkedIdleLimit = 90 * 24 * time.Hour
	// LinkNonceTTL is how long a link nonce is valid.
	LinkNonceTTL = 10 * time.Minute
)

// Service is the login service.
type Service struct {
	store      store.Store
	signer     *tokens.Signer
	refreshMAC *tokens.MAC
	challenges *pow.Issuer
	google     IDTokenVerifier
	now        func() time.Time
}

// NewService returns a Service. now may be nil to use the system clock.
func NewService(st store.Store, signer *tokens.Signer, refreshMAC *tokens.MAC, challenges *pow.Issuer, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, signer: signer, refreshMAC: refreshMAC, challenges: challenges, now: now}
}

// WithGoogle enables Google linking. It returns s.
func (s *Service) WithGoogle(v IDTokenVerifier) *Service {
	s.google = v
	return s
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
	if !rec.ExpiresAt.IsZero() && !now.Before(rec.ExpiresAt) {
		return AccessToken{}, tokens.ErrInvalidRefreshToken
	}
	if now.Sub(rec.LastUsedAt) >= lastUsedInterval {
		var expires time.Time
		if !rec.ExpiresAt.IsZero() {
			expires = now.Add(LinkedIdleLimit)
		}
		if err := s.store.MarkRefreshTokenUsed(ctx, rec.PlayerID, rec.TokenID, now, expires); err != nil && !errors.Is(err, store.ErrNotFound) {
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

// Profile is the player's own record and the providers it is linked to.
type Profile struct {
	store.Player
	Linked []string
}

// LoadProfile returns the player's own record and links.
func (s *Service) LoadProfile(ctx context.Context, playerID string) (Profile, error) {
	p, err := s.LoadPlayer(ctx, playerID)
	if err != nil {
		return Profile{}, err
	}
	links, err := s.store.LoadLinks(ctx, playerID)
	if err != nil {
		return Profile{}, err
	}
	linked := []string{}
	for _, l := range links {
		linked = append(linked, l.Provider)
	}
	return Profile{Player: p, Linked: linked}, nil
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

// LinkNonce is an issued link nonce and the client ID to use with it.
type LinkNonce struct {
	Nonce          string
	GoogleClientID string
	ExpiresAt      time.Time
}

// IssueLinkNonce returns a nonce for the player to put in its sign-in request
// to Google. It stores nothing.
func (s *Service) IssueLinkNonce(playerID string) (LinkNonce, error) {
	if s.google == nil {
		return LinkNonce{}, ErrLinkingUnavailable
	}
	exp := s.now().Add(LinkNonceTTL).Truncate(time.Second)
	nonce, err := tokens.NewLinkNonce(s.refreshMAC, playerID, exp)
	if err != nil {
		return LinkNonce{}, err
	}
	return LinkNonce{Nonce: nonce, GoogleClientID: s.google.ClientID(), ExpiresAt: exp}, nil
}

// LinkResult is the outcome of LinkGoogle. If Switched, the Google account
// was already linked to another player, and Player holds that player's new
// credentials; the caller's own player is unchanged.
type LinkResult struct {
	Switched bool
	Player   NewPlayer
}

// LinkGoogle links the caller to the Google account in idToken, or, if that
// account is linked to another player, issues a refresh token for that
// player. The nonce and token are checked before any storage access.
func (s *Service) LinkGoogle(ctx context.Context, callerID, idToken, nonce string) (LinkResult, error) {
	if s.google == nil {
		return LinkResult{}, ErrLinkingUnavailable
	}
	if err := tokens.CheckLinkNonce(s.refreshMAC, nonce, callerID, s.now()); err != nil {
		return LinkResult{}, ErrInvalidLink
	}
	subject, err := s.google.Verify(ctx, idToken, nonce)
	if s.google.IsUnavailable(err) {
		return LinkResult{}, ErrProviderUnavailable
	}
	if err != nil {
		return LinkResult{}, ErrInvalidLink
	}
	// A conditional write fails if another request changed the link at the
	// same moment; reading again then gives the right outcome.
	for attempt := 0; attempt < 3; attempt++ {
		result, err := s.linkOnce(ctx, callerID, store.ProviderGoogle, subject)
		if !errors.Is(err, errRetryLink) {
			return result, err
		}
	}
	return LinkResult{}, ErrLinkConflict
}

var errRetryLink = errors.New("login: retry link")

func (s *Service) linkOnce(ctx context.Context, callerID, provider, subject string) (LinkResult, error) {
	owner, err := s.store.LoadLinkedPlayer(ctx, provider, subject)
	switch {
	case err == nil && owner == callerID:
		return LinkResult{}, nil
	case err == nil:
		return s.switchTo(ctx, owner, provider, subject)
	case !errors.Is(err, store.ErrNotFound):
		return LinkResult{}, err
	}
	links, err := s.store.LoadLinks(ctx, callerID)
	if err != nil {
		return LinkResult{}, err
	}
	for _, l := range links {
		if l.Provider == provider {
			return LinkResult{}, ErrAlreadyLinked
		}
	}
	now := s.now().UTC()
	err = s.store.CreateLink(ctx, store.Link{PlayerID: callerID, Provider: provider, Subject: subject, LinkedAt: now}, now.Add(LinkedIdleLimit))
	switch {
	case errors.Is(err, store.ErrExists):
		return LinkResult{}, errRetryLink
	case errors.Is(err, store.ErrNotFound):
		return LinkResult{}, ErrPlayerNotFound
	}
	return LinkResult{}, err
}

// switchTo issues a new refresh token for the player linked to the account.
func (s *Service) switchTo(ctx context.Context, owner, provider, subject string) (LinkResult, error) {
	p, err := s.store.LoadPlayer(ctx, owner)
	if errors.Is(err, store.ErrNotFound) {
		// Deleting that player failed part-way and left its lookup.
		if err := s.store.DeleteStaleLink(ctx, provider, subject, owner); err != nil {
			return LinkResult{}, err
		}
		return LinkResult{}, errRetryLink
	}
	if err != nil {
		return LinkResult{}, err
	}
	if p.Status == store.StatusBanned {
		return LinkResult{}, ErrPlayerBanned
	}
	tokenID, err := newID("r_")
	if err != nil {
		return LinkResult{}, err
	}
	refresh, secretHash, err := tokens.NewRefreshToken(s.refreshMAC, owner, tokenID)
	if err != nil {
		return LinkResult{}, err
	}
	now := s.now().UTC()
	err = s.store.AddRefreshToken(ctx, store.RefreshRecord{
		PlayerID: owner, TokenID: tokenID, SecretHash: secretHash,
		CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(LinkedIdleLimit),
	})
	if errors.Is(err, store.ErrNotFound) {
		return LinkResult{}, errRetryLink
	}
	if err != nil {
		return LinkResult{}, err
	}
	access, err := s.signAccessToken(owner)
	if err != nil {
		return LinkResult{}, err
	}
	return LinkResult{Switched: true, Player: NewPlayer{PlayerID: owner, DisplayName: p.DisplayName, RefreshToken: refresh, Access: access}}, nil
}
