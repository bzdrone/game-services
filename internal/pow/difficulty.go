package pow

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// ReloadInterval is the shortest time between reads of a reloading
	// difficulty, so an operator's change takes effect within about this long.
	ReloadInterval = time.Minute
	// reloadTimeout bounds one read, so a slow store delays a request only
	// briefly.
	reloadTimeout = 2 * time.Second
)

// Difficulty reports the current proof-of-work difficulty in leading zero
// bits. The issuer calls Current for every challenge it issues or checks, so
// it must be cheap and safe for concurrent use.
type Difficulty interface {
	Current() int
}

// Fixed is a difficulty that never changes.
type Fixed int

// Current returns f.
func (f Fixed) Current() int { return int(f) }

// ParseDifficulty parses a stored difficulty: a decimal number from 0 to
// MaxDifficulty. Surrounding white space is ignored.
func ParseDifficulty(s string) (int, error) {
	d, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("pow: difficulty %q is not a number", s)
	}
	if d < 0 || d > MaxDifficulty {
		return 0, fmt.Errorf("pow: difficulty %d is outside 0 to %d", d, MaxDifficulty)
	}
	return d, nil
}

// ReloadingDifficulty is a difficulty kept in an outside store, such as an
// SSM parameter, so an operator can change it without a deployment. It is
// read once at start and again at most once per ReloadInterval, during the
// request that finds the interval has passed. A failed or invalid read keeps
// the last good value until the next attempt.
type ReloadingDifficulty struct {
	load func(context.Context) (string, error)
	now  func() time.Time

	mu          sync.Mutex
	value       int
	attemptedAt time.Time
}

// NewReloadingDifficulty reads the difficulty with load and returns it as a
// reloading Difficulty. It fails if that first read fails or the value is
// invalid, so a service never starts without a known difficulty. now may be
// nil to use the system clock.
func NewReloadingDifficulty(ctx context.Context, load func(context.Context) (string, error), now func() time.Time) (*ReloadingDifficulty, error) {
	if now == nil {
		now = time.Now
	}
	s, err := load(ctx)
	if err != nil {
		return nil, fmt.Errorf("pow: reading difficulty: %w", err)
	}
	value, err := ParseDifficulty(s)
	if err != nil {
		return nil, err
	}
	return &ReloadingDifficulty{load: load, now: now, value: value, attemptedAt: now()}, nil
}

// Current returns the difficulty, reading it again first if ReloadInterval
// has passed since the last attempt. Concurrent callers wait for that read.
func (d *ReloadingDifficulty) Current() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if now.Sub(d.attemptedAt) < ReloadInterval {
		return d.value
	}
	d.attemptedAt = now

	ctx, cancel := context.WithTimeout(context.Background(), reloadTimeout)
	defer cancel()
	s, err := d.load(ctx)
	if err != nil {
		log.Printf("pow difficulty: read failed, keeping %d: %v", d.value, err)
		return d.value
	}
	value, err := ParseDifficulty(s)
	if err != nil {
		log.Printf("pow difficulty: keeping %d: %v", d.value, err)
		return d.value
	}
	if value != d.value {
		log.Printf("pow difficulty: changed from %d to %d", d.value, value)
		d.value = value
	}
	return d.value
}
