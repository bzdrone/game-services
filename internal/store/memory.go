package store

import (
	"context"
	"sync"
	"time"
)

// Memory is an in-memory Store for local development and tests.
type Memory struct {
	mu      sync.Mutex
	players map[string]Player
	tokens  map[string]map[string]RefreshRecord // player ID -> token ID -> record
}

// NewMemory returns an empty Memory store.
func NewMemory() *Memory {
	return &Memory{players: map[string]Player{}, tokens: map[string]map[string]RefreshRecord{}}
}

// CreatePlayer implements Store.
func (m *Memory) CreatePlayer(_ context.Context, p Player, r RefreshRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.players[p.ID]; ok {
		return ErrExists
	}
	m.players[p.ID] = p
	m.tokens[p.ID] = map[string]RefreshRecord{r.TokenID: r}
	return nil
}

// LoadPlayer implements Store.
func (m *Memory) LoadPlayer(_ context.Context, playerID string) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.players[playerID]
	if !ok {
		return Player{}, ErrNotFound
	}
	return p, nil
}

// LoadRefreshToken implements Store.
func (m *Memory) LoadRefreshToken(_ context.Context, playerID, tokenID string) (RefreshRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.tokens[playerID][tokenID]
	if !ok {
		return RefreshRecord{}, ErrNotFound
	}
	return r, nil
}

// MarkRefreshTokenUsed implements Store.
func (m *Memory) MarkRefreshTokenUsed(_ context.Context, playerID, tokenID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.tokens[playerID][tokenID]
	if !ok {
		return ErrNotFound
	}
	r.LastUsedAt = at
	m.tokens[playerID][tokenID] = r
	return nil
}

// SetDisplayName implements Store.
func (m *Memory) SetDisplayName(_ context.Context, playerID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.players[playerID]
	if !ok {
		return ErrNotFound
	}
	p.DisplayName = name
	m.players[playerID] = p
	return nil
}

// DeletePlayer implements Store.
func (m *Memory) DeletePlayer(_ context.Context, playerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.players, playerID)
	delete(m.tokens, playerID)
	return nil
}
