// Package leaderboards keeps each player's best result per board, maintains
// each board's top list, and publishes it as a static file.
package leaderboards

// Order says which scores rank higher.
type Order int

// Orders.
const (
	HigherIsBetter Order = iota
	LowerIsBetter
)

func (o Order) String() string {
	if o == LowerIsBetter {
		return "lower"
	}
	return "higher"
}

// Board is one game's board for one ruleset version. A balance change gets a
// new ruleset, and so a new board, instead of mixing incomparable scores.
type Board struct {
	ID       string
	Ruleset  string
	Order    Order
	MinScore int64
	MaxScore int64
	// Closed boards accept no new results, but keep their entries and files,
	// and still lose a deleted player's entries.
	Closed bool
}

// Key is the board's storage key, such as "time-to-spare#1".
func (b Board) Key() string { return b.ID + "#" + b.Ruleset }

// FilePath is the published file's path under the board files' base, such
// as "time-to-spare/1.json".
func (b Board) FilePath() string { return b.ID + "/" + b.Ruleset + ".json" }

// TopSize is how many entries a top list keeps and publishes.
const TopSize = 100

// timeToSpareMaxScore bounds Time to Spare's score: stages cleared times
// 100000, plus deciseconds of banked time capped at an hour. A finish clears
// all 8 stages, so the most is 836000; a DNF scores less. Agreed with Pocket
// Lab on 2026-12-12, in place of the 2026-12-11 bound of 36000, while ruleset
// 1 is still in development. Changing it is a release agreed with the game
// (see services/leaderboards/first-slice.md).
const timeToSpareMaxScore = 836000

// Boards are the boards this service accepts: their one authoritative
// definition. Adding or closing a board is a release.
var Boards = []Board{
	{ID: "time-to-spare", Ruleset: "1", Order: HigherIsBetter, MinScore: 0, MaxScore: timeToSpareMaxScore},
}
