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
	links   map[string]map[string]Link          // player ID -> provider -> link
	lookups map[string]string                   // provider + "#" + subject -> player ID
}

// NewMemory returns an empty Memory store.
func NewMemory() *Memory {
	return &Memory{
		players: map[string]Player{},
		tokens:  map[string]map[string]RefreshRecord{},
		links:   map[string]map[string]Link{},
		lookups: map[string]string{},
	}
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
func (m *Memory) MarkRefreshTokenUsed(_ context.Context, playerID, tokenID string, at, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.tokens[playerID][tokenID]
	if !ok {
		return ErrNotFound
	}
	r.LastUsedAt = at
	if !expiresAt.IsZero() {
		r.ExpiresAt = expiresAt
	}
	m.tokens[playerID][tokenID] = r
	return nil
}

// AddRefreshToken implements Store.
func (m *Memory) AddRefreshToken(_ context.Context, r RefreshRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.players[r.PlayerID]; !ok {
		return ErrNotFound
	}
	m.tokens[r.PlayerID][r.TokenID] = r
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
	for provider, l := range m.links[playerID] {
		if m.lookups[provider+"#"+l.Subject] == playerID {
			delete(m.lookups, provider+"#"+l.Subject)
		}
	}
	delete(m.players, playerID)
	delete(m.tokens, playerID)
	delete(m.links, playerID)
	return nil
}

// LoadLinks implements Store.
func (m *Memory) LoadLinks(_ context.Context, playerID string) ([]Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Link
	for _, l := range m.links[playerID] {
		out = append(out, l)
	}
	return out, nil
}

// LoadLinkedPlayer implements Store.
func (m *Memory) LoadLinkedPlayer(_ context.Context, provider, subject string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.lookups[provider+"#"+subject]
	if !ok {
		return "", ErrNotFound
	}
	return id, nil
}

// CreateLink implements Store.
func (m *Memory) CreateLink(_ context.Context, l Link, tokenExpiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.players[l.PlayerID]; !ok {
		return ErrNotFound
	}
	if _, ok := m.lookups[l.Provider+"#"+l.Subject]; ok {
		return ErrExists
	}
	if _, ok := m.links[l.PlayerID][l.Provider]; ok {
		return ErrExists
	}
	m.lookups[l.Provider+"#"+l.Subject] = l.PlayerID
	if m.links[l.PlayerID] == nil {
		m.links[l.PlayerID] = map[string]Link{}
	}
	m.links[l.PlayerID][l.Provider] = l
	for id, r := range m.tokens[l.PlayerID] {
		r.ExpiresAt = tokenExpiresAt
		m.tokens[l.PlayerID][id] = r
	}
	return nil
}

// DeleteStaleLink implements Store.
func (m *Memory) DeleteStaleLink(_ context.Context, provider, subject, playerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lookups[provider+"#"+subject] == playerID {
		delete(m.lookups, provider+"#"+subject)
	}
	return nil
}
