package store

import (
	"context"
	"slices"
	"sync"
)

// MemoryLeaderboard is an in-memory Leaderboard for local development and
// tests.
type MemoryLeaderboard struct {
	mu      sync.Mutex
	best    map[string]map[string]BoardEntry // board -> player ID -> entry
	tops    map[string]TopList
	members map[string]map[string]bool // player ID -> boards
}

// NewMemoryLeaderboard returns an empty MemoryLeaderboard.
func NewMemoryLeaderboard() *MemoryLeaderboard {
	return &MemoryLeaderboard{
		best:    map[string]map[string]BoardEntry{},
		tops:    map[string]TopList{},
		members: map[string]map[string]bool{},
	}
}

// LoadBest implements Leaderboard.
func (m *MemoryLeaderboard) LoadBest(_ context.Context, board, playerID string) (BoardEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.best[board][playerID]
	if !ok {
		return BoardEntry{}, ErrNotFound
	}
	return e, nil
}

// SaveBest implements Leaderboard.
func (m *MemoryLeaderboard) SaveBest(_ context.Context, board string, e BoardEntry, previous *BoardEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, ok := m.best[board][e.PlayerID]
	if previous == nil && ok || previous != nil && (!ok || stored.Score != previous.Score) {
		return ErrConflict
	}
	if m.best[board] == nil {
		m.best[board] = map[string]BoardEntry{}
	}
	m.best[board][e.PlayerID] = e
	if m.members[e.PlayerID] == nil {
		m.members[e.PlayerID] = map[string]bool{}
	}
	m.members[e.PlayerID][board] = true
	return nil
}

// LoadTop implements Leaderboard.
func (m *MemoryLeaderboard) LoadTop(_ context.Context, board string) (TopList, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tops[board]
	return TopList{Version: t.Version, Entries: slices.Clone(t.Entries)}, nil
}

// SaveTop implements Leaderboard.
func (m *MemoryLeaderboard) SaveTop(_ context.Context, board string, entries []BoardEntry, previous int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tops[board].Version != previous {
		return ErrConflict
	}
	m.tops[board] = TopList{Version: previous + 1, Entries: slices.Clone(entries)}
	return nil
}

// ListPlayerBoards implements Leaderboard.
func (m *MemoryLeaderboard) ListPlayerBoards(_ context.Context, playerID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var boards []string
	for b := range m.members[playerID] {
		boards = append(boards, b)
	}
	slices.Sort(boards)
	return boards, nil
}

// DeleteBest implements Leaderboard.
func (m *MemoryLeaderboard) DeleteBest(_ context.Context, board, playerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.best[board], playerID)
	delete(m.members[playerID], board)
	if len(m.members[playerID]) == 0 {
		delete(m.members, playerID)
	}
	return nil
}
