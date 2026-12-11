package pow

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"gameservices/internal/tokens"
)

// fakeStore stands in for the parameter store: it returns value or err and
// counts reads.
type fakeStore struct {
	value       string
	err         error
	reads       int
	hadDeadline bool
}

func (f *fakeStore) load(ctx context.Context) (string, error) {
	f.reads++
	_, f.hadDeadline = ctx.Deadline()
	return f.value, f.err
}

func TestParseDifficulty(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"16", 16, true},
		{" 20\n", 20, true},
		{"0", 0, true},
		{"32", 32, true},
		{"33", 0, false},
		{"-1", 0, false},
		{"", 0, false},
		{"sixteen", 0, false},
		{"16.5", 0, false},
	} {
		got, err := ParseDifficulty(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("ParseDifficulty(%q) = %d, %v; want %d, ok=%v", tc.in, got, err, tc.want, tc.ok)
		}
	}
}

func TestReloadingDifficultyRefusesToStartWithoutAGoodValue(t *testing.T) {
	for name, store := range map[string]*fakeStore{
		"read fails":   {err: errors.New("access denied")},
		"out of range": {value: "40"},
		"not a number": {value: "high"},
	} {
		if _, err := NewReloadingDifficulty(context.Background(), store.load, nil); err == nil {
			t.Errorf("%s: started anyway", name)
		}
	}
}

func TestReloadingDifficultyRereadsAtMostOncePerInterval(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	store := &fakeStore{value: "16"}
	d, err := NewReloadingDifficulty(context.Background(), store.load, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Current(); got != 16 || store.reads != 1 {
		t.Fatalf("after start: difficulty %d, reads %d; want 16, 1", got, store.reads)
	}

	// An operator raises it. Within the interval the old value stands, unread.
	store.value = "20"
	now = now.Add(ReloadInterval - time.Second)
	if got := d.Current(); got != 16 || store.reads != 1 {
		t.Fatalf("within interval: difficulty %d, reads %d; want 16, 1", got, store.reads)
	}

	// Once the interval has passed, the next call reads the new value, with a
	// deadline so a slow store cannot hold the request.
	now = now.Add(time.Second)
	if got := d.Current(); got != 20 || store.reads != 2 {
		t.Fatalf("after interval: difficulty %d, reads %d; want 20, 2", got, store.reads)
	}
	if !store.hadDeadline {
		t.Fatal("reload had no deadline")
	}
	if got := d.Current(); got != 20 || store.reads != 2 {
		t.Fatalf("straight after reload: difficulty %d, reads %d; want 20, 2", got, store.reads)
	}
}

func TestReloadingDifficultyKeepsLastGoodValue(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	store := &fakeStore{value: "18"}
	d, err := NewReloadingDifficulty(context.Background(), store.load, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}

	// A failed read keeps 18 and waits a full interval before trying again,
	// rather than reading on every request while the store is down.
	store.err = errors.New("throttled")
	now = now.Add(ReloadInterval)
	if got := d.Current(); got != 18 {
		t.Fatalf("after failed read: difficulty %d, want 18", got)
	}
	reads := store.reads
	now = now.Add(time.Second)
	d.Current()
	if store.reads != reads {
		t.Fatal("retried before the interval passed")
	}

	// An invalid stored value is also ignored.
	store.err = nil
	store.value = "99"
	now = now.Add(ReloadInterval)
	if got := d.Current(); got != 18 {
		t.Fatalf("after invalid value: difficulty %d, want 18", got)
	}

	// A good value is picked up again, including a lower one.
	store.value = "12"
	now = now.Add(ReloadInterval)
	if got := d.Current(); got != 12 {
		t.Fatalf("after recovery: difficulty %d, want 12", got)
	}
}

// A raise reaches the issuer without rebuilding it: a challenge issued before
// the raise is refused with ErrDifficultyTooLow, and a new one carries the new
// difficulty. A later lowering still accepts challenges issued at the higher
// difficulty.
func TestIssuerFollowsReloadedDifficulty(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	store := &fakeStore{value: "4"}
	d, err := NewReloadingDifficulty(context.Background(), store.load, clock)
	if err != nil {
		t.Fatal(err)
	}
	mac, err := tokens.NewMAC(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	i, err := NewIssuer(mac, d, 2*time.Minute, clock)
	if err != nil {
		t.Fatal(err)
	}

	old, err := i.IssueChallenge()
	if err != nil {
		t.Fatal(err)
	}
	oldNonce := Solve(old.Value, old.Difficulty)

	store.value = "8"
	now = now.Add(ReloadInterval)
	if _, err := i.VerifySolution(old.Value, oldNonce); !errors.Is(err, ErrDifficultyTooLow) {
		t.Fatalf("old challenge after raise: %v, want ErrDifficultyTooLow", err)
	}
	raised, err := i.IssueChallenge()
	if err != nil {
		t.Fatal(err)
	}
	if raised.Difficulty != 8 {
		t.Fatalf("new challenge difficulty %d, want 8", raised.Difficulty)
	}
	raisedNonce := Solve(raised.Value, raised.Difficulty)

	store.value = "4"
	now = now.Add(ReloadInterval)
	if _, err := i.VerifySolution(raised.Value, raisedNonce); err != nil {
		t.Fatalf("higher-difficulty challenge after lowering: %v", err)
	}
}

func TestIssuerRejectsBadDifficulty(t *testing.T) {
	mac, err := tokens.NewMAC(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewIssuer(mac, nil, time.Minute, nil); err == nil {
		t.Error("nil difficulty accepted")
	}
	if _, err := NewIssuer(mac, Fixed(MaxDifficulty+1), time.Minute, nil); err == nil {
		t.Error("out-of-range difficulty accepted")
	}
}
