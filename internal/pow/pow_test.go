package pow

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"gameservices/internal/tokens"
)

func newIssuer(t *testing.T, difficulty int, now *time.Time) *Issuer {
	t.Helper()
	mac, err := tokens.NewMAC(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	i, err := NewIssuer(mac, Fixed(difficulty), 2*time.Minute, func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestSolvedChallengeVerifies(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	i := newIssuer(t, 8, &now)
	c, err := i.IssueChallenge()
	if err != nil {
		t.Fatal(err)
	}
	nonce := Solve(c.Value, c.Difficulty)
	random, err := i.VerifySolution(c.Value, nonce)
	if err != nil {
		t.Fatalf("VerifySolution: %v", err)
	}
	if len(random) != randomBytes {
		t.Fatalf("random length %d", len(random))
	}
}

func TestChallengesAreUnique(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	i := newIssuer(t, 0, &now)
	a, _ := i.IssueChallenge()
	b, _ := i.IssueChallenge()
	if a.Value == b.Value {
		t.Fatal("two challenges were identical")
	}
}

func TestRejections(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	i := newIssuer(t, 8, &now)
	c, _ := i.IssueChallenge()
	nonce := Solve(c.Value, c.Difficulty)

	// A nonce that does not meet the difficulty.
	bad := nonce + 1
	for HasEnoughWork(c.Value, bad, c.Difficulty) {
		bad++
	}
	if _, err := i.VerifySolution(c.Value, bad); !errors.Is(err, ErrInsufficientWork) {
		t.Errorf("insufficient work: got %v", err)
	}

	// A tampered challenge: lower the difficulty field.
	tampered := strings.Replace(c.Value, ".8.", ".0.", 1)
	if tampered == c.Value {
		t.Fatal("test setup: difficulty field not found")
	}
	if _, err := i.VerifySolution(tampered, 0); !errors.Is(err, ErrInvalidChallenge) {
		t.Errorf("tampered: got %v", err)
	}

	// Garbage.
	for _, s := range []string{"", "a.b.c", "1.2.3.4.5", "x.8.abc.def"} {
		if _, err := i.VerifySolution(s, 0); !errors.Is(err, ErrInvalidChallenge) {
			t.Errorf("garbage %q: got %v", s, err)
		}
	}

	// Expired.
	now = now.Add(3 * time.Minute)
	if _, err := i.VerifySolution(c.Value, nonce); !errors.Is(err, ErrChallengeExpired) {
		t.Errorf("expired: got %v", err)
	}
}

func TestRaisedDifficultyRejectsOlderChallenges(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	mac, _ := tokens.NewMAC(bytes.Repeat([]byte{7}, 32))
	low, _ := NewIssuer(mac, Fixed(4), 2*time.Minute, func() time.Time { return now })
	high, _ := NewIssuer(mac, Fixed(12), 2*time.Minute, func() time.Time { return now })
	c, _ := low.IssueChallenge()
	nonce := Solve(c.Value, c.Difficulty)
	if _, err := high.VerifySolution(c.Value, nonce); !errors.Is(err, ErrDifficultyTooLow) {
		t.Fatalf("got %v", err)
	}
}

func TestLeadingZeroBits(t *testing.T) {
	var h [32]byte
	if got := LeadingZeroBits(h); got != 256 {
		t.Errorf("all zero: %d", got)
	}
	h[0] = 0x01
	if got := LeadingZeroBits(h); got != 7 {
		t.Errorf("0x01: %d", got)
	}
	h[0], h[1] = 0, 0x40
	if got := LeadingZeroBits(h); got != 9 {
		t.Errorf("0x00 0x40: %d", got)
	}
}
