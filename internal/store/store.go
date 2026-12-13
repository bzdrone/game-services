// Package store defines player storage and its implementations.
package store

import (
	"context"
	"errors"
	"time"
)

// Player status values.
const (
	StatusActive = "active"
	StatusBanned = "banned"
)

var (
	// ErrExists means the player already exists.
	ErrExists = errors.New("store: already exists")
	// ErrNotFound means the item does not exist.
	ErrNotFound = errors.New("store: not found")
)

// Player is a player's profile record.
type Player struct {
	ID          string
	DisplayName string
	CreatedAt   time.Time
	Status      string
}

// RefreshRecord is a stored refresh token. Only a hash of the secret is kept.
type RefreshRecord struct {
	PlayerID   string
	TokenID    string
	SecretHash string
	CreatedAt  time.Time
	LastUsedAt time.Time
	// ExpiresAt is when an unused token stops working. Zero means never, as
	// for a guest's tokens.
	ExpiresAt time.Time
}

// ProviderGoogle names Google in links.
const ProviderGoogle = "google"

// Link joins a player to an account at an identity provider.
type Link struct {
	PlayerID string
	Provider string
	// Subject is the provider's account ID, such as Google's sub claim.
	Subject  string
	LinkedAt time.Time
}

// Store is the storage the login service needs.
type Store interface {
	// CreatePlayer stores a new player and its first refresh token together.
	// It returns ErrExists if the player ID is already taken.
	CreatePlayer(ctx context.Context, p Player, r RefreshRecord) error
	// LoadPlayer returns ErrNotFound if the player does not exist.
	LoadPlayer(ctx context.Context, playerID string) (Player, error)
	// LoadRefreshToken returns ErrNotFound if the token does not exist.
	LoadRefreshToken(ctx context.Context, playerID, tokenID string) (RefreshRecord, error)
	// MarkRefreshTokenUsed records when a token was last used, and sets its
	// expiry unless expiresAt is zero.
	MarkRefreshTokenUsed(ctx context.Context, playerID, tokenID string, at, expiresAt time.Time) error
	// AddRefreshToken stores another refresh token for an existing player.
	// It returns ErrNotFound if the player does not exist.
	AddRefreshToken(ctx context.Context, r RefreshRecord) error
	// SetDisplayName returns ErrNotFound if the player does not exist.
	SetDisplayName(ctx context.Context, playerID, name string) error
	// DeletePlayer removes the player, all its refresh tokens and its links.
	DeletePlayer(ctx context.Context, playerID string) error

	// LoadLinks returns the player's links, in no particular order.
	LoadLinks(ctx context.Context, playerID string) ([]Link, error)
	// LoadLinkedPlayer returns the ID of the player linked to the provider's
	// account, or ErrNotFound.
	LoadLinkedPlayer(ctx context.Context, provider, subject string) (string, error)
	// CreateLink links an existing player to the provider's account, and sets
	// tokenExpiresAt on every refresh token the player has. It returns
	// ErrExists if the account is linked to a player, or the player is linked
	// at that provider, and ErrNotFound if the player does not exist.
	CreateLink(ctx context.Context, l Link, tokenExpiresAt time.Time) error
	// DeleteStaleLink removes the lookup from the provider's account to
	// playerID, left behind if deleting that player failed part-way. It does
	// nothing if the account is linked to another player.
	DeleteStaleLink(ctx context.Context, provider, subject, playerID string) error
}
