package leaderboards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gameservices/internal/boardfiles"
	"gameservices/internal/store"
)

var (
	testBoard   = Board{ID: "test", Ruleset: "1", Order: HigherIsBetter, MinScore: 0, MaxScore: 1000}
	lowerBoard  = Board{ID: "golf", Ruleset: "1", Order: LowerIsBetter, MinScore: 1, MaxScore: 1000}
	closedBoard = Board{ID: "old", Ruleset: "0", Order: HigherIsBetter, MaxScore: 1000, Closed: true}
)

type fixture struct {
	svc     *Service
	store   store.Leaderboard
	players *store.Memory
	files   *boardfiles.Memory
	clock   *time.Time
}

func newFixture(t *testing.T, st store.Leaderboard) *fixture {
	t.Helper()
	if st == nil {
		st = store.NewMemoryLeaderboard()
	}
	now := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	f := &fixture{store: st, players: store.NewMemory(), files: boardfiles.NewMemory(), clock: &now}
	f.svc = NewService([]Board{testBoard, lowerBoard, closedBoard}, st, f.players, f.files, "https://boards.test", func() time.Time {
		*f.clock = f.clock.Add(time.Second) // every call is a later receipt
		return *f.clock
	})
	return f
}

func (f *fixture) addPlayer(t *testing.T, id, name string) {
	t.Helper()
	err := f.players.CreatePlayer(context.Background(),
		store.Player{ID: id, DisplayName: name, Status: store.StatusActive},
		store.RefreshRecord{PlayerID: id, TokenID: "r_" + id})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) post(t *testing.T, b Board, id string, score int64) Outcome {
	t.Helper()
	out, err := f.svc.PostResult(context.Background(), id, Result{Board: b.ID, Ruleset: b.Ruleset, Score: score})
	if err != nil {
		t.Fatalf("post %s %d: %v", id, score, err)
	}
	return out
}

type published struct {
	Board, Ruleset, Order, UpdatedAt string
	Entries                          []struct {
		Rank        int    `json:"rank"`
		PlayerID    string `json:"player_id"`
		DisplayName string `json:"display_name"`
		Score       int64  `json:"score"`
		FinishedOn  string `json:"finished_on"`
	}
}

func (f *fixture) file(t *testing.T, b Board) published {
	t.Helper()
	data := f.files.File(b.FilePath())
	if data == nil {
		t.Fatalf("no file for %s", b.FilePath())
	}
	var p published
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBestOnlyAndRank(t *testing.T) {
	f := newFixture(t, nil)
	f.addPlayer(t, "p_a", "Pilot A")
	f.addPlayer(t, "p_b", "Pilot B")

	out := f.post(t, testBoard, "p_a", 400)
	if !out.Improved || out.BestScore != 400 || out.Rank != 1 || out.BoardURL != "https://boards.test/test/1.json" {
		t.Fatalf("first result: %+v", out)
	}
	if out := f.post(t, testBoard, "p_a", 300); out.Improved || out.BestScore != 400 || out.Rank != 1 {
		t.Fatalf("worse result: %+v", out)
	}
	if out := f.post(t, testBoard, "p_a", 400); out.Improved || out.BestScore != 400 {
		t.Fatalf("same result again: %+v", out)
	}
	if out := f.post(t, testBoard, "p_b", 500); !out.Improved || out.Rank != 1 {
		t.Fatalf("second player: %+v", out)
	}
	if out := f.post(t, testBoard, "p_a", 300); out.Rank != 2 {
		t.Fatalf("first player after being passed: %+v", out)
	}
	p := f.file(t, testBoard)
	if p.Order != "higher" || len(p.Entries) != 2 || p.Entries[0].PlayerID != "p_b" || p.Entries[1].DisplayName != "Pilot A" || p.Entries[1].Rank != 2 {
		t.Fatalf("file: %+v", p)
	}
}

func TestTiesKeepTheEarlierBest(t *testing.T) {
	f := newFixture(t, nil)
	f.addPlayer(t, "p_z", "First")
	f.addPlayer(t, "p_a", "Second")
	f.post(t, testBoard, "p_z", 100)
	if out := f.post(t, testBoard, "p_a", 100); out.Rank != 2 {
		t.Fatalf("a later equal score ranks %d, want 2", out.Rank)
	}
}

func TestLowerIsBetter(t *testing.T) {
	f := newFixture(t, nil)
	f.addPlayer(t, "p_a", "A")
	f.post(t, lowerBoard, "p_a", 90)
	if out := f.post(t, lowerBoard, "p_a", 70); !out.Improved || out.BestScore != 70 {
		t.Fatalf("lower score: %+v", out)
	}
	if out := f.post(t, lowerBoard, "p_a", 80); out.Improved {
		t.Fatalf("higher score improved: %+v", out)
	}
	if p := f.file(t, lowerBoard); p.Order != "lower" {
		t.Fatalf("order %q", p.Order)
	}
}

func TestTopListKeepsOneHundred(t *testing.T) {
	f := newFixture(t, nil)
	for i := 0; i <= TopSize; i++ { // 101 players, scores 0..100
		id := fmt.Sprintf("p_%03d", i)
		f.addPlayer(t, id, id)
		f.post(t, testBoard, id, int64(i))
	}
	p := f.file(t, testBoard)
	if len(p.Entries) != TopSize || p.Entries[0].Score != 100 || p.Entries[TopSize-1].Score != 1 {
		t.Fatalf("top list: %d entries, first %d, last %d", len(p.Entries), p.Entries[0].Score, p.Entries[len(p.Entries)-1].Score)
	}
	// The lowest player is off the list but keeps their best.
	if out := f.post(t, testBoard, "p_000", 0); out.Rank != 0 || out.BestScore != 0 {
		t.Fatalf("player off the list: %+v", out)
	}
	// Moving up puts them back on, without growing the list.
	if out := f.post(t, testBoard, "p_000", 1000); out.Rank != 1 {
		t.Fatalf("player moving up: %+v", out)
	}
	if p := f.file(t, testBoard); len(p.Entries) != TopSize {
		t.Fatalf("list grew to %d", len(p.Entries))
	}
}

func TestRejectedResults(t *testing.T) {
	f := newFixture(t, nil)
	f.addPlayer(t, "p_a", "A")
	ctx := context.Background()
	cases := []struct {
		name string
		r    Result
		want error
	}{
		{"unknown board", Result{Board: "nope", Ruleset: "1", Score: 1}, ErrUnknownBoard},
		{"unknown ruleset", Result{Board: "test", Ruleset: "2", Score: 1}, ErrUnknownBoard},
		{"closed board", Result{Board: "old", Ruleset: "0", Score: 1}, ErrUnknownBoard},
		{"above bounds", Result{Board: "test", Ruleset: "1", Score: 1001}, ErrInvalidScore},
		{"below bounds", Result{Board: "test", Ruleset: "1", Score: -1}, ErrInvalidScore},
	}
	for _, tc := range cases {
		if _, err := f.svc.PostResult(ctx, "p_a", tc.r); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
	if _, err := f.svc.PostResult(ctx, "p_gone", Result{Board: "test", Ruleset: "1", Score: 1}); !errors.Is(err, ErrPlayerNotFound) {
		t.Errorf("deleted player: got %v", err)
	}
}

func TestFinishTimeIsKeptOnlyWhenPlausible(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	now := *f.clock
	cases := []struct {
		at   time.Time
		want string
	}{
		{now.Add(-time.Hour), now.Add(-time.Hour).Format(time.DateOnly)},
		{time.Time{}, ""},
		{time.Date(2019, 12, 31, 0, 0, 0, 0, time.UTC), ""},
		{now.Add(48 * time.Hour), ""},
	}
	for i, tc := range cases {
		id := fmt.Sprintf("p_%d", i)
		f.addPlayer(t, id, id)
		if _, err := f.svc.PostResult(ctx, id, Result{Board: "test", Ruleset: "1", Score: int64(100 - i), FinishedAt: tc.at}); err != nil {
			t.Fatal(err)
		}
	}
	p := f.file(t, testBoard)
	for i, tc := range cases {
		if got := p.Entries[i].FinishedOn; got != tc.want {
			t.Errorf("case %d: finished_on %q, want %q", i, got, tc.want)
		}
	}
}

func TestFileShowsOnlyWhatTheBoardShows(t *testing.T) {
	f := newFixture(t, nil)
	f.addPlayer(t, "p_a", "A")
	f.post(t, testBoard, "p_a", 5)
	var raw map[string]any
	if err := json.Unmarshal(f.files.File(testBoard.FilePath()), &raw); err != nil {
		t.Fatal(err)
	}
	entry := raw["entries"].([]any)[0].(map[string]any)
	for k := range entry {
		switch k {
		case "rank", "player_id", "display_name", "score", "finished_on":
		default:
			t.Errorf("published field %q", k)
		}
	}
}

func TestRemovePlayer(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	f.addPlayer(t, "p_a", "A")
	f.addPlayer(t, "p_b", "B")
	f.post(t, testBoard, "p_a", 10)
	f.post(t, testBoard, "p_b", 5)
	f.post(t, lowerBoard, "p_a", 10)

	if err := f.svc.RemovePlayer(ctx, "p_a"); err != nil {
		t.Fatal(err)
	}
	if p := f.file(t, testBoard); len(p.Entries) != 1 || p.Entries[0].PlayerID != "p_b" {
		t.Fatalf("test board after removal: %+v", p.Entries)
	}
	if p := f.file(t, lowerBoard); len(p.Entries) != 0 {
		t.Fatalf("golf board after removal: %+v", p.Entries)
	}
	if boards, _ := f.store.ListPlayerBoards(ctx, "p_a"); len(boards) != 0 {
		t.Fatalf("memberships left: %v", boards)
	}
	if _, err := f.store.LoadBest(ctx, testBoard.Key(), "p_a"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("entry left: %v", err)
	}
	if err := f.svc.RemovePlayer(ctx, "p_a"); err != nil {
		t.Fatalf("second removal: %v", err)
	}
}

// racingStore makes the first SaveBest and SaveTop lose a race: another
// writer changes the stored item just before.
type racingStore struct {
	store.Leaderboard
	bestRaced, topRaced bool
	rival               store.BoardEntry
}

func (r *racingStore) SaveBest(ctx context.Context, board string, e store.BoardEntry, previous *store.BoardEntry) error {
	if !r.bestRaced {
		r.bestRaced = true
		rival := e
		rival.Score = e.Score + 1 // a better result from the same player's other device
		if err := r.Leaderboard.SaveBest(ctx, board, rival, previous); err != nil {
			return err
		}
		return store.ErrConflict
	}
	return r.Leaderboard.SaveBest(ctx, board, e, previous)
}

func (r *racingStore) SaveTop(ctx context.Context, board string, entries []store.BoardEntry, previous int64) error {
	if !r.topRaced {
		r.topRaced = true
		if err := r.Leaderboard.SaveTop(ctx, board, []store.BoardEntry{r.rival}, previous); err != nil {
			return err
		}
		return store.ErrConflict
	}
	return r.Leaderboard.SaveTop(ctx, board, entries, previous)
}

func TestLostRacesAreRetried(t *testing.T) {
	rs := &racingStore{Leaderboard: store.NewMemoryLeaderboard(), rival: store.BoardEntry{PlayerID: "p_r", DisplayName: "Rival", Score: 900, ReceivedAt: time.Unix(0, 0)}}
	f := newFixture(t, rs)
	f.addPlayer(t, "p_a", "A")

	out := f.post(t, testBoard, "p_a", 100)
	// The other device's better result won the race, and is the best.
	if out.Improved || out.BestScore != 101 {
		t.Fatalf("after lost best race: %+v", out)
	}
	// The rival who won the top-list race is kept, above the player.
	p := f.file(t, testBoard)
	if len(p.Entries) != 2 || p.Entries[0].PlayerID != "p_r" || p.Entries[1].Score != 101 || out.Rank != 2 {
		t.Fatalf("after lost top race: %+v, rank %d", p.Entries, out.Rank)
	}
}

func TestConcurrentPlayersAllReachTheList(t *testing.T) {
	f := newFixture(t, nil)
	var mu sync.Mutex
	f.svc.now = func() time.Time { // the fixture's clock is not safe for goroutines
		mu.Lock()
		defer mu.Unlock()
		*f.clock = f.clock.Add(time.Second)
		return *f.clock
	}
	const n = 20
	for i := 0; i < n; i++ {
		f.addPlayer(t, fmt.Sprintf("p_%02d", i), "P")
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := Result{Board: "test", Ruleset: "1", Score: int64(i)}
			// A lost race past the retries is an error the client retries.
			for try := 0; try < 50; try++ {
				if _, err := f.svc.PostResult(context.Background(), fmt.Sprintf("p_%02d", i), r); err == nil {
					return
				}
			}
			t.Errorf("player %d never posted", i)
		}(i)
	}
	wg.Wait()
	top, err := f.store.LoadTop(context.Background(), testBoard.Key())
	if err != nil {
		t.Fatal(err)
	}
	if len(top.Entries) != n {
		t.Fatalf("%d entries, want %d", len(top.Entries), n)
	}
	for i, e := range top.Entries {
		if e.Score != int64(n-1-i) {
			t.Fatalf("entry %d has score %d", i, e.Score)
		}
	}
}

type failingFiles struct{ fails int }

func (f *failingFiles) PublishFile(context.Context, string, []byte) error {
	f.fails++
	return errors.New("unavailable")
}

func TestPublishFailureDoesNotFailTheResult(t *testing.T) {
	f := newFixture(t, nil)
	files := &failingFiles{}
	f.svc.files = files
	f.addPlayer(t, "p_a", "A")
	if out := f.post(t, testBoard, "p_a", 10); !out.Improved || out.Rank != 1 {
		t.Fatalf("result: %+v", out)
	}
	if files.fails != 1 {
		t.Fatalf("publish attempts %d", files.fails)
	}
}
