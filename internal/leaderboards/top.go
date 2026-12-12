package leaderboards

import (
	"slices"

	"gameservices/internal/store"
)

// IsBetter reports whether score a ranks above score b on a board with
// order o. Equal scores are not better: the earlier one keeps its place.
func IsBetter(o Order, a, b int64) bool {
	if o == LowerIsBetter {
		return a < b
	}
	return a > b
}

// ranksAbove reports whether entry a ranks above entry b: the better score,
// then the earlier receipt, then the player ID so the order is total.
func ranksAbove(o Order, a, b store.BoardEntry) bool {
	if a.Score != b.Score {
		return IsBetter(o, a.Score, b.Score)
	}
	if !a.ReceivedAt.Equal(b.ReceivedAt) {
		return a.ReceivedAt.Before(b.ReceivedAt)
	}
	return a.PlayerID < b.PlayerID
}

// withEntry returns the top list with e as its player's entry, sorted and cut
// to TopSize, and whether that differs from entries. entries is not changed.
func withEntry(o Order, entries []store.BoardEntry, e store.BoardEntry) ([]store.BoardEntry, bool) {
	next := slices.DeleteFunc(slices.Clone(entries), func(x store.BoardEntry) bool { return x.PlayerID == e.PlayerID })
	next = append(next, e)
	slices.SortStableFunc(next, func(a, b store.BoardEntry) int {
		switch {
		case ranksAbove(o, a, b):
			return -1
		case ranksAbove(o, b, a):
			return 1
		}
		return 0
	})
	if len(next) > TopSize {
		next = next[:TopSize]
	}
	return next, !isSameList(entries, next)
}

// withoutPlayer returns the top list without the player's entry, and whether
// it was there.
func withoutPlayer(entries []store.BoardEntry, playerID string) ([]store.BoardEntry, bool) {
	next := slices.DeleteFunc(slices.Clone(entries), func(x store.BoardEntry) bool { return x.PlayerID == playerID })
	return next, len(next) != len(entries)
}

// rankOf returns the player's 1-based place in the list, or 0 if absent.
func rankOf(entries []store.BoardEntry, playerID string) int {
	for i, e := range entries {
		if e.PlayerID == playerID {
			return i + 1
		}
	}
	return 0
}

func isSameList(a, b []store.BoardEntry) bool {
	return slices.EqualFunc(a, b, func(x, y store.BoardEntry) bool {
		return x.PlayerID == y.PlayerID && x.DisplayName == y.DisplayName && x.Score == y.Score &&
			x.FinishedAt.Equal(y.FinishedAt) && x.ReceivedAt.Equal(y.ReceivedAt)
	})
}
