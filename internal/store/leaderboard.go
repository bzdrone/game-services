package store

import (
	"context"
	"errors"
	"time"
)

// ErrConflict means a conditional write lost a race: the stored item changed
// since it was read. The caller rereads and tries again.
var ErrConflict = errors.New("store: changed since read")

// BoardEntry is a player's best result on one board.
type BoardEntry struct {
	PlayerID    string
	DisplayName string
	Score       int64
	FinishedAt  time.Time // device time; zero when unknown
	ReceivedAt  time.Time // server time; sets the order of equal scores
}

// TopList is a board's stored top entries, best first. Version counts its
// writes, so a write can be made conditional on nothing having changed.
type TopList struct {
	Version int64
	Entries []BoardEntry
}

// Leaderboard is the storage the leaderboard service needs. It lives in its
// own table, apart from player identities. Board keys are opaque strings
// chosen by the caller, such as "time-to-spare#1".
type Leaderboard interface {
	// LoadBest returns ErrNotFound if the player has no entry on the board.
	LoadBest(ctx context.Context, board, playerID string) (BoardEntry, error)
	// SaveBest stores e as the player's best and records that the player is
	// on the board. previous is the entry it replaces, or nil if there was
	// none; it returns ErrConflict if the stored entry no longer matches.
	SaveBest(ctx context.Context, board string, e BoardEntry, previous *BoardEntry) error
	// LoadTop returns the board's top list, or an empty one at version 0.
	LoadTop(ctx context.Context, board string) (TopList, error)
	// SaveTop stores the top list with version previous+1. It returns
	// ErrConflict if the stored version is no longer previous.
	SaveTop(ctx context.Context, board string, entries []BoardEntry, previous int64) error
	// ListPlayerBoards returns the boards the player has an entry on.
	ListPlayerBoards(ctx context.Context, playerID string) ([]string, error)
	// DeleteBest removes the player's entry and membership on the board.
	DeleteBest(ctx context.Context, board, playerID string) error
}
