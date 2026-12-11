// Package pow issues and checks stateless proof-of-work challenges.
//
// A challenge is "<expiry>.<difficulty>.<random>.<tag>": an expiry in Unix
// seconds, the required number of leading zero bits, 16 random bytes, and an
// HMAC tag over the other three. The server stores nothing; the tag proves it
// issued the challenge. A solution is a nonce such that
// SHA-256(challenge || nonce as 8 big-endian bytes) starts with at least
// difficulty zero bits.
package pow

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/bits"
	"strconv"
	"time"

	"gameservices/internal/tokens"
)

const (
	purpose = "pow-challenge-v1"
	// MaxDifficulty bounds the difficulty a challenge may carry.
	MaxDifficulty = 32
	randomBytes   = 16
)

var (
	// ErrInvalidChallenge means the challenge is malformed or was not issued by this server.
	ErrInvalidChallenge = errors.New("pow: invalid challenge")
	// ErrChallengeExpired means the challenge is past its expiry.
	ErrChallengeExpired = errors.New("pow: challenge expired")
	// ErrDifficultyTooLow means the challenge was issued at a difficulty below the current one.
	ErrDifficultyTooLow = errors.New("pow: challenge difficulty below current requirement")
	// ErrInsufficientWork means the nonce does not meet the difficulty.
	ErrInsufficientWork = errors.New("pow: insufficient work")
)

// Challenge is an issued challenge.
type Challenge struct {
	Value      string
	Difficulty int
	ExpiresAt  time.Time
}

// Issuer issues and checks challenges.
type Issuer struct {
	mac        *tokens.MAC
	difficulty Difficulty
	ttl        time.Duration
	now        func() time.Time
}

// NewIssuer returns an Issuer that reads difficulty for every challenge it
// issues or checks. now may be nil to use the system clock.
func NewIssuer(mac *tokens.MAC, difficulty Difficulty, ttl time.Duration, now func() time.Time) (*Issuer, error) {
	if difficulty == nil {
		return nil, errors.New("pow: no difficulty")
	}
	if d := difficulty.Current(); d < 0 || d > MaxDifficulty {
		return nil, errors.New("pow: difficulty out of range")
	}
	if ttl <= 0 {
		return nil, errors.New("pow: lifetime must be positive")
	}
	if now == nil {
		now = time.Now
	}
	return &Issuer{mac: mac, difficulty: difficulty, ttl: ttl, now: now}, nil
}

// IssueChallenge returns a fresh challenge at the current difficulty.
func (i *Issuer) IssueChallenge() (Challenge, error) {
	difficulty := i.difficulty.Current()
	if difficulty < 0 || difficulty > MaxDifficulty {
		return Challenge{}, errors.New("pow: difficulty out of range")
	}
	raw := make([]byte, randomBytes)
	if _, err := rand.Read(raw); err != nil {
		return Challenge{}, err
	}
	exp := i.now().Add(i.ttl).Truncate(time.Second)
	expS := strconv.FormatInt(exp.Unix(), 10)
	diffS := strconv.Itoa(difficulty)
	rnd := base64.RawURLEncoding.EncodeToString(raw)
	tag := i.mac.Tag(purpose, expS, diffS, rnd)
	return Challenge{
		Value:      expS + "." + diffS + "." + rnd + "." + tag,
		Difficulty: difficulty,
		ExpiresAt:  exp,
	}, nil
}

// VerifySolution checks a solved challenge, cheapest check first, and returns
// the challenge's random bytes. It does no storage access.
func (i *Issuer) VerifySolution(challenge string, nonce uint64) ([]byte, error) {
	if len(challenge) > 200 {
		return nil, ErrInvalidChallenge
	}
	expS, diffS, rnd, tag, ok := split(challenge)
	if !ok || !i.mac.HasValidTag(tag, purpose, expS, diffS, rnd) {
		return nil, ErrInvalidChallenge
	}
	exp, err1 := strconv.ParseInt(expS, 10, 64)
	diff, err2 := strconv.Atoi(diffS)
	raw, err3 := base64.RawURLEncoding.DecodeString(rnd)
	if err1 != nil || err2 != nil || err3 != nil || len(raw) != randomBytes || diff < 0 || diff > MaxDifficulty {
		return nil, ErrInvalidChallenge
	}
	if i.now().Unix() > exp {
		return nil, ErrChallengeExpired
	}
	if diff < i.difficulty.Current() {
		return nil, ErrDifficultyTooLow
	}
	if !HasEnoughWork(challenge, nonce, diff) {
		return nil, ErrInsufficientWork
	}
	return raw, nil
}

// HasEnoughWork reports whether nonce solves challenge at difficulty.
func HasEnoughWork(challenge string, nonce uint64, difficulty int) bool {
	return LeadingZeroBits(Hash(challenge, nonce)) >= difficulty
}

// Hash returns SHA-256(challenge || nonce as 8 big-endian bytes).
func Hash(challenge string, nonce uint64) [32]byte {
	buf := make([]byte, len(challenge)+8)
	copy(buf, challenge)
	binary.BigEndian.PutUint64(buf[len(challenge):], nonce)
	return sha256.Sum256(buf)
}

// LeadingZeroBits counts the leading zero bits of h.
func LeadingZeroBits(h [32]byte) int {
	n := 0
	for _, b := range h {
		if b != 0 {
			return n + bits.LeadingZeros8(b)
		}
		n += 8
	}
	return n
}

// Solve finds a nonce for challenge at difficulty. Clients call this; the
// server only verifies.
func Solve(challenge string, difficulty int) uint64 {
	for nonce := uint64(0); ; nonce++ {
		if HasEnoughWork(challenge, nonce, difficulty) {
			return nonce
		}
	}
}

// DifficultyOf reads the difficulty field of a challenge without checking it.
func DifficultyOf(challenge string) (int, bool) {
	_, diffS, _, _, ok := split(challenge)
	if !ok {
		return 0, false
	}
	d, err := strconv.Atoi(diffS)
	if err != nil || d < 0 || d > MaxDifficulty {
		return 0, false
	}
	return d, true
}

func split(challenge string) (exp, diff, rnd, tag string, ok bool) {
	var parts [4]string
	start, n := 0, 0
	for idx := 0; idx <= len(challenge); idx++ {
		if idx == len(challenge) || challenge[idx] == '.' {
			if n == 4 || idx == start {
				return "", "", "", "", false
			}
			parts[n] = challenge[start:idx]
			n++
			start = idx + 1
		}
	}
	if n != 4 {
		return "", "", "", "", false
	}
	return parts[0], parts[1], parts[2], parts[3], true
}
