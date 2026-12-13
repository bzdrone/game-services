package login

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"gameservices/internal/pow"
	"gameservices/internal/store"
	"gameservices/internal/tokens"
)

// fakeGoogle accepts tokens of the form "<sub>|<nonce>".
type fakeGoogle struct{}

func (fakeGoogle) ClientID() string { return "client" }
func (fakeGoogle) Verify(_ context.Context, token, nonce string) (string, error) {
	sub, n, ok := strings.Cut(token, "|")
	if !ok || n != nonce || sub == "" {
		return "", errors.New("bad token")
	}
	return sub, nil
}
func (fakeGoogle) IsUnavailable(error) bool { return false }

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *testClock) add(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

type fixture struct {
	t     *testing.T
	svc   *Service
	clock *testClock
}

func newFixture(t *testing.T, st store.Store) *fixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	clk := &testClock{now: time.Unix(1_800_000_000, 0)}
	signer, err := tokens.NewSigner(key, "k1", "https://issuer.test", 15*time.Minute, clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	macKey := make([]byte, 32)
	_, _ = rand.Read(macKey)
	mac, _ := tokens.NewMAC(macKey)
	issuer, err := pow.NewIssuer(mac, pow.Fixed(1), time.Minute, clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, signer, mac, issuer, clk.Now).WithGoogle(fakeGoogle{})
	return &fixture{t: t, svc: svc, clock: clk}
}

func (f *fixture) player() NewPlayer {
	f.t.Helper()
	c, err := f.svc.IssueChallenge()
	if err != nil {
		f.t.Fatal(err)
	}
	p, err := f.svc.CreatePlayer(context.Background(), c.Value, pow.Solve(c.Value, c.Difficulty))
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) link(playerID, sub string) (LinkResult, error) {
	f.t.Helper()
	n, err := f.svc.IssueLinkNonce(playerID)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.svc.LinkGoogle(context.Background(), playerID, sub+"|"+n.Nonce, n.Nonce)
}

func TestLinkedTokensExpireWhenIdle(t *testing.T) {
	f := newFixture(t, store.NewMemory())
	ctx := context.Background()
	guest := f.player()
	linked := f.player()
	if _, err := f.link(linked.PlayerID, "111"); err != nil {
		t.Fatal(err)
	}
	// Used every 80 days, a linked token keeps working.
	for i := 0; i < 3; i++ {
		f.clock.add(80 * 24 * time.Hour)
		if _, err := f.svc.RefreshSession(ctx, linked.RefreshToken); err != nil {
			t.Fatalf("use %d: %v", i, err)
		}
	}
	// Left unused past the limit, it stops working.
	f.clock.add(LinkedIdleLimit)
	if _, err := f.svc.RefreshSession(ctx, linked.RefreshToken); !errors.Is(err, tokens.ErrInvalidRefreshToken) {
		t.Fatalf("idle linked token: got %v", err)
	}
	// A guest token never expires.
	if _, err := f.svc.RefreshSession(ctx, guest.RefreshToken); err != nil {
		t.Fatalf("guest token: %v", err)
	}
}

func TestSwitchedTokenExpiresWhenIdle(t *testing.T) {
	f := newFixture(t, store.NewMemory())
	a, b := f.player(), f.player()
	if _, err := f.link(a.PlayerID, "111"); err != nil {
		t.Fatal(err)
	}
	out, err := f.link(b.PlayerID, "111")
	if err != nil || !out.Switched || out.Player.PlayerID != a.PlayerID {
		t.Fatalf("switch: %+v %v", out, err)
	}
	f.clock.add(LinkedIdleLimit - time.Hour)
	if _, err := f.svc.RefreshSession(context.Background(), out.Player.RefreshToken); err != nil {
		t.Fatalf("before the limit: %v", err)
	}
	f.clock.add(LinkedIdleLimit)
	if _, err := f.svc.RefreshSession(context.Background(), out.Player.RefreshToken); !errors.Is(err, tokens.ErrInvalidRefreshToken) {
		t.Fatalf("idle switched token: got %v", err)
	}
}

func TestExpiredNonceRefused(t *testing.T) {
	f := newFixture(t, store.NewMemory())
	p := f.player()
	n, _ := f.svc.IssueLinkNonce(p.PlayerID)
	f.clock.add(LinkNonceTTL + time.Second)
	if _, err := f.svc.LinkGoogle(context.Background(), p.PlayerID, "111|"+n.Nonce, n.Nonce); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("got %v", err)
	}
}

// racingStore links the same Google account to another player just before
// the caller's CreateLink, as a concurrent request would.
type racingStore struct {
	*store.Memory
	rival string
	once  sync.Once
}

func (r *racingStore) CreateLink(ctx context.Context, l store.Link, exp time.Time) error {
	r.once.Do(func() {
		rival := l
		rival.PlayerID = r.rival
		if err := r.Memory.CreateLink(ctx, rival, exp); err != nil {
			panic(err)
		}
	})
	return r.Memory.CreateLink(ctx, l, exp)
}

func TestRacingLinksEndInOneOwner(t *testing.T) {
	st := &racingStore{Memory: store.NewMemory()}
	f := newFixture(t, st)
	rival, caller := f.player(), f.player()
	st.rival = rival.PlayerID
	out, err := f.link(caller.PlayerID, "111")
	if err != nil || !out.Switched || out.Player.PlayerID != rival.PlayerID {
		t.Fatalf("got %+v %v, want a switch to the rival", out, err)
	}
	links, _ := st.LoadLinks(context.Background(), caller.PlayerID)
	if len(links) != 0 {
		t.Fatalf("caller linked too: %v", links)
	}
}

// staleStore reports the Google account linked to a deleted player once.
type staleStore struct {
	*store.Memory
	deletedStale bool
}

func (s *staleStore) LoadLinkedPlayer(ctx context.Context, provider, subject string) (string, error) {
	if !s.deletedStale {
		return "p_deleted", nil
	}
	return s.Memory.LoadLinkedPlayer(ctx, provider, subject)
}

func (s *staleStore) DeleteStaleLink(ctx context.Context, provider, subject, playerID string) error {
	if playerID == "p_deleted" {
		s.deletedStale = true
	}
	return s.Memory.DeleteStaleLink(ctx, provider, subject, playerID)
}

func TestStaleLookupIsRemoved(t *testing.T) {
	st := &staleStore{Memory: store.NewMemory()}
	f := newFixture(t, st)
	p := f.player()
	out, err := f.link(p.PlayerID, "111")
	if err != nil || out.Switched {
		t.Fatalf("got %+v %v, want linked", out, err)
	}
	if !st.deletedStale {
		t.Fatal("stale lookup not removed")
	}
}

// bannedStore reports one player as banned.
type bannedStore struct {
	*store.Memory
	banned string
}

func (b *bannedStore) LoadPlayer(ctx context.Context, id string) (store.Player, error) {
	p, err := b.Memory.LoadPlayer(ctx, id)
	if id == b.banned {
		p.Status = store.StatusBanned
	}
	return p, err
}

func TestNoSwitchToBannedPlayer(t *testing.T) {
	st := &bannedStore{Memory: store.NewMemory()}
	f := newFixture(t, st)
	a, b := f.player(), f.player()
	if _, err := f.link(a.PlayerID, "111"); err != nil {
		t.Fatal(err)
	}
	st.banned = a.PlayerID
	if _, err := f.link(b.PlayerID, "111"); !errors.Is(err, ErrPlayerBanned) {
		t.Fatalf("got %v", err)
	}
}

func TestLinkingDeletedCallerFails(t *testing.T) {
	f := newFixture(t, store.NewMemory())
	p := f.player()
	n, _ := f.svc.IssueLinkNonce(p.PlayerID)
	if err := f.svc.DeletePlayer(context.Background(), p.PlayerID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.LinkGoogle(context.Background(), p.PlayerID, "111|"+n.Nonce, n.Nonce); !errors.Is(err, ErrPlayerNotFound) {
		t.Fatalf("got %v", err)
	}
}
