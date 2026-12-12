package leaderboards

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"time"

	"gameservices/internal/store"
)

var (
	// ErrUnknownBoard means no open board has that ID and ruleset.
	ErrUnknownBoard = errors.New("leaderboards: unknown board")
	// ErrInvalidScore means the score is outside the board's bounds.
	ErrInvalidScore = errors.New("leaderboards: score out of bounds")
	// ErrPlayerNotFound means the player was deleted after the access token
	// was issued.
	ErrPlayerNotFound = errors.New("leaderboards: player not found")
)

// attempts is how many times a conditional write is tried before giving up:
// the first try and two retries after a lost race.
const attempts = 3

// earliestFinish is the earliest device time accepted for a result; anything
// before it is a clock that was never set.
var earliestFinish = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

// PlayerLoader reads a player's login record, for the display name.
type PlayerLoader interface {
	LoadPlayer(ctx context.Context, playerID string) (store.Player, error)
}

// Publisher writes a published board file. path is relative to the board
// files' base, such as "time-to-spare/1.json".
type Publisher interface {
	PublishFile(ctx context.Context, path string, body []byte) error
}

// Service is the leaderboard service.
type Service struct {
	boards  map[string]Board // by Key
	store   store.Leaderboard
	players PlayerLoader
	files   Publisher
	fileURL string
	now     func() time.Time
}

// NewService returns a Service for boards. fileURL is the public base URL of
// the published files; now may be nil to use the system clock.
func NewService(boards []Board, st store.Leaderboard, players PlayerLoader, files Publisher, fileURL string, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	byKey := map[string]Board{}
	for _, b := range boards {
		byKey[b.Key()] = b
	}
	return &Service{boards: byKey, store: st, players: players, files: files, fileURL: fileURL, now: now}
}

// Result is one player's own result for a finished run.
type Result struct {
	Board      string
	Ruleset    string
	Score      int64
	FinishedAt time.Time // device time; zero if the device has no clock
}

// Outcome is what posting a result did.
type Outcome struct {
	Improved  bool   // the result is the player's new best
	BestScore int64  // the player's best on the board, after this result
	Rank      int    // the player's place in the top list, or 0 outside it
	BoardURL  string // the published board file
}

// PostResult records the result if it beats the player's best, and keeps the
// board's top list and published file up to date. Posting the same result
// twice changes nothing the second time, so clients may retry.
func (s *Service) PostResult(ctx context.Context, playerID string, r Result) (Outcome, error) {
	b, ok := s.boards[r.Board+"#"+r.Ruleset]
	if !ok || b.Closed {
		return Outcome{}, ErrUnknownBoard
	}
	if r.Score < b.MinScore || r.Score > b.MaxScore {
		return Outcome{}, ErrInvalidScore
	}
	now := s.now().UTC()
	player, err := s.players.LoadPlayer(ctx, playerID)
	if errors.Is(err, store.ErrNotFound) {
		return Outcome{}, ErrPlayerNotFound
	}
	if err != nil {
		return Outcome{}, err
	}
	entry := store.BoardEntry{
		PlayerID: player.ID, DisplayName: player.DisplayName, Score: r.Score,
		FinishedAt: plausibleFinish(r.FinishedAt, now), ReceivedAt: now,
	}

	best, improved, err := s.saveIfBest(ctx, b, entry)
	if err != nil {
		return Outcome{}, err
	}
	// Even an unimproved result checks the top list, so a retry after a
	// failed top-list write repairs it.
	top, err := s.updateTop(ctx, b, func(entries []store.BoardEntry) ([]store.BoardEntry, bool) {
		return withEntry(b.Order, entries, best)
	})
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{Improved: improved, BestScore: best.Score, Rank: rankOf(top, playerID), BoardURL: s.fileURL + "/" + b.FilePath()}, nil
}

// saveIfBest stores entry if it beats the player's stored best, and returns
// the player's best afterwards and whether entry became it.
func (s *Service) saveIfBest(ctx context.Context, b Board, entry store.BoardEntry) (store.BoardEntry, bool, error) {
	for attempt := 1; ; attempt++ {
		stored, err := s.store.LoadBest(ctx, b.Key(), entry.PlayerID)
		var previous *store.BoardEntry
		switch {
		case errors.Is(err, store.ErrNotFound):
		case err != nil:
			return store.BoardEntry{}, false, err
		default:
			if !IsBetter(b.Order, entry.Score, stored.Score) {
				return stored, false, nil
			}
			previous = &stored
		}
		err = s.store.SaveBest(ctx, b.Key(), entry, previous)
		if errors.Is(err, store.ErrConflict) && attempt < attempts {
			continue
		}
		if err != nil {
			return store.BoardEntry{}, false, err
		}
		return entry, true, nil
	}
}

// updateTop applies change to the board's top list, writes it if it changed,
// publishes it, and returns the resulting list.
func (s *Service) updateTop(ctx context.Context, b Board, change func([]store.BoardEntry) ([]store.BoardEntry, bool)) ([]store.BoardEntry, error) {
	for attempt := 1; ; attempt++ {
		top, err := s.store.LoadTop(ctx, b.Key())
		if err != nil {
			return nil, err
		}
		next, changed := change(top.Entries)
		if !changed {
			return top.Entries, nil
		}
		err = s.store.SaveTop(ctx, b.Key(), next, top.Version)
		if errors.Is(err, store.ErrConflict) && attempt < attempts {
			continue
		}
		if err != nil {
			return nil, err
		}
		s.publish(ctx, b, next)
		return next, nil
	}
}

// publish writes the board's file. The stored top list is the authority and
// the file is derived from it, so a failure is logged and the next change
// rewrites the file.
func (s *Service) publish(ctx context.Context, b Board, entries []store.BoardEntry) {
	body, err := BoardFile(b, entries, s.now())
	if err == nil {
		err = s.files.PublishFile(ctx, b.FilePath(), body)
	}
	if err != nil {
		log.Printf("publishing %s: %v", b.FilePath(), err)
	}
}

// RemovePlayer removes the player's entries from every board and republishes
// the boards whose top lists they were on. It runs before the player's login
// record is deleted, and can be run again if it fails part-way.
func (s *Service) RemovePlayer(ctx context.Context, playerID string) error {
	keys, err := s.store.ListPlayerBoards(ctx, playerID)
	if err != nil {
		return err
	}
	for _, k := range keys {
		// The top list first: membership is how a retry finds the board. A
		// board no longer defined has no file to keep, but its entry still
		// goes.
		if b, ok := s.boards[k]; ok {
			if _, err := s.updateTop(ctx, b, func(entries []store.BoardEntry) ([]store.BoardEntry, bool) {
				return withoutPlayer(entries, playerID)
			}); err != nil {
				return err
			}
		}
		if err := s.store.DeleteBest(ctx, k, playerID); err != nil {
			return err
		}
	}
	return nil
}

// plausibleFinish returns the device's finish time, or zero if the device's
// clock is clearly wrong: before 2020, or more than a day ahead. It keeps the
// device's UTC offset, so the published date is the day the player saw.
func plausibleFinish(t, now time.Time) time.Time {
	if t.IsZero() || t.Before(earliestFinish) || t.After(now.Add(24*time.Hour)) {
		return time.Time{}
	}
	return t
}

type boardFile struct {
	Board     string      `json:"board"`
	Ruleset   string      `json:"ruleset"`
	Order     string      `json:"order"`
	UpdatedAt string      `json:"updated_at"`
	Entries   []fileEntry `json:"entries"`
}

type fileEntry struct {
	Rank        int    `json:"rank"`
	PlayerID    string `json:"player_id"`
	DisplayName string `json:"display_name"`
	Score       int64  `json:"score"`
	FinishedOn  string `json:"finished_on,omitempty"`
}

// BoardFile renders a top list as the published JSON file. Only what the
// board shows: no receipt times, and the finish date, in the device's own
// offset, without the time.
func BoardFile(b Board, entries []store.BoardEntry, updated time.Time) ([]byte, error) {
	f := boardFile{
		Board: b.ID, Ruleset: b.Ruleset, Order: b.Order.String(),
		UpdatedAt: updated.UTC().Format(time.RFC3339), Entries: make([]fileEntry, 0, len(entries)),
	}
	for i, e := range entries {
		fe := fileEntry{Rank: i + 1, PlayerID: e.PlayerID, DisplayName: e.DisplayName, Score: e.Score}
		if !e.FinishedAt.IsZero() {
			fe.FinishedOn = e.FinishedAt.Format(time.DateOnly) // in the device's own offset
		}
		f.Entries = append(f.Entries, fe)
	}
	return json.MarshalIndent(f, "", "  ")
}
