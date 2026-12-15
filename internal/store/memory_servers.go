package store

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
)

// MemoryServers is an in-memory Servers store for local development and tests.
type MemoryServers struct {
	mu       sync.Mutex
	listings map[string]map[string]Server    // service -> endpointKey -> Server
	byID     map[string]ServerRef            // serverID -> ServerRef
	byPlayer map[string]map[string]ServerRef // playerID -> serverID -> ServerRef
}

// NewMemoryServers returns an empty MemoryServers store.
func NewMemoryServers() *MemoryServers {
	return &MemoryServers{
		listings: map[string]map[string]Server{},
		byID:     map[string]ServerRef{},
		byPlayer: map[string]map[string]ServerRef{},
	}
}

// LoadServerByEndpoint implements Servers.
func (m *MemoryServers) LoadServerByEndpoint(_ context.Context, service, endpointKey string) (Server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.listings[service][endpointKey]
	if !ok {
		return Server{}, ErrNotFound
	}
	return s, nil
}

// LoadServerByID implements Servers.
func (m *MemoryServers) LoadServerByID(_ context.Context, serverID string) (Server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ref, ok := m.byID[serverID]
	if !ok {
		return Server{}, ErrNotFound
	}
	s, ok := m.listings[ref.Service][ref.EndpointKey]
	if !ok || s.ID != serverID {
		return Server{}, ErrNotFound
	}
	return s, nil
}

// SaveServer implements Servers.
func (m *MemoryServers) SaveServer(_ context.Context, s Server, previousID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep := EndpointKey(s.PublicIP, s.LANAddress, s.Port)
	existing, ok := m.listings[s.Service][ep]
	if previousID != "" {
		if !ok || existing.ID != previousID || existing.OwnerID != s.OwnerID {
			return ErrConflict
		}
	} else {
		if ok && existing.ExpiresAt.After(now) {
			return ErrConflict
		}
	}

	if m.listings[s.Service] == nil {
		m.listings[s.Service] = map[string]Server{}
	}
	m.listings[s.Service][ep] = s

	ref := ServerRef{
		ID:          s.ID,
		OwnerID:     s.OwnerID,
		Service:     s.Service,
		EndpointKey: ep,
		ExpiresAt:   s.ExpiresAt,
	}
	m.byID[s.ID] = ref
	if m.byPlayer[s.OwnerID] == nil {
		m.byPlayer[s.OwnerID] = map[string]ServerRef{}
	}
	m.byPlayer[s.OwnerID][s.ID] = ref
	return nil
}

// UpdateServerWANPort implements Servers.
func (m *MemoryServers) UpdateServerWANPort(_ context.Context, s Server, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ep := EndpointKey(s.PublicIP, s.LANAddress, s.Port)
	existing, ok := m.listings[s.Service][ep]
	if !ok || existing.ID != s.ID || existing.OwnerID != s.OwnerID || !existing.ExpiresAt.After(now) {
		return ErrConflict
	}
	existing.WANPort = s.WANPort
	m.listings[s.Service][ep] = existing
	return nil
}

// ListServiceServers implements Servers.
func (m *MemoryServers) ListServiceServers(_ context.Context, service string, limit int) ([]Server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	byEP := m.listings[service]
	if len(byEP) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(byEP))
	for ep := range byEP {
		keys = append(keys, ep)
	}
	slices.Sort(keys)
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	out := make([]Server, 0, len(keys))
	for _, ep := range keys {
		out = append(out, byEP[ep])
	}
	return out, nil
}

// ListPlayerServers implements Servers.
func (m *MemoryServers) ListPlayerServers(_ context.Context, playerID string) ([]ServerRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	refs := m.byPlayer[playerID]
	if len(refs) == 0 {
		return nil, nil
	}
	out := make([]ServerRef, 0, len(refs))
	for _, r := range refs {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b ServerRef) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// DeleteServer implements Servers.
func (m *MemoryServers) DeleteServer(_ context.Context, ref ServerRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.listings[ref.Service][ref.EndpointKey]; ok && existing.ID == ref.ID {
		delete(m.listings[ref.Service], ref.EndpointKey)
		if len(m.listings[ref.Service]) == 0 {
			delete(m.listings, ref.Service)
		}
	}
	delete(m.byID, ref.ID)
	delete(m.byPlayer[ref.OwnerID], ref.ID)
	if len(m.byPlayer[ref.OwnerID]) == 0 {
		delete(m.byPlayer, ref.OwnerID)
	}
	return nil
}
