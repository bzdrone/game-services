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
	// MarkRefreshTokenUsed records when a token was last used.
	MarkRefreshTokenUsed(ctx context.Context, playerID, tokenID string, at time.Time) error
	// SetDisplayName returns ErrNotFound if the player does not exist.
	SetDisplayName(ctx context.Context, playerID, name string) error
	// DeletePlayer removes the player and all its refresh tokens.
	DeletePlayer(ctx context.Context, playerID string) error
}
