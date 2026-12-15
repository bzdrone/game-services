package servers_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"gameservices/internal/servers"
	"gameservices/internal/store"
)

type fakePlayers struct {
	mu      sync.Mutex
	players map[string]store.Player
}

func newFakePlayers(ids ...string) *fakePlayers {
	m := map[string]store.Player{}
	for _, id := range ids {
		m[id] = store.Player{ID: id, DisplayName: "Pilot", Status: store.StatusActive}
	}
	return &fakePlayers{players: m}
}

func (f *fakePlayers) LoadPlayer(_ context.Context, id string) (store.Player, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.players[id]
	if !ok {
		return store.Player{}, store.ErrNotFound
	}
	return p, nil
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestService(playerIDs ...string) (*servers.Service, *store.MemoryServers, *fakePlayers, *fakeClock) {
	st := store.NewMemoryServers()
	players := newFakePlayers(playerIDs...)
	clk := &fakeClock{now: time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)}
	svc := servers.NewService(st, players, clk.Now)
	return svc, st, players, clk
}

func TestValidation(t *testing.T) {
	for _, valid := range []string{"townsweep.1", "abc", "game-v2_0", strings.Repeat("a", 48)} {
		if err := servers.ValidateService(valid); err != nil {
			t.Errorf("ValidateService(%q) = %v, want nil", valid, err)
		}
	}
	for _, invalid := range []string{"", "ab", strings.Repeat("a", 49), "Game.1", ".abc", "abc.", "-abc", "abc_", "a..b", "a/b"} {
		if err := servers.ValidateService(invalid); !errors.Is(err, servers.ErrInvalidService) {
			t.Errorf("ValidateService(%q) = %v, want ErrInvalidService", invalid, err)
		}
	}

	for _, port := range []int{1, 6869, 65535} {
		if err := servers.ValidatePort(port); err != nil {
			t.Errorf("ValidatePort(%d) = %v, want nil", port, err)
		}
	}
	for _, port := range []int{0, -1, 65536} {
		if err := servers.ValidatePort(port); !errors.Is(err, servers.ErrInvalidPort) {
			t.Errorf("ValidatePort(%d) = %v, want ErrInvalidPort", port, err)
		}
	}

	for _, name := range []string{"", "A", "Alice's Game #1", strings.Repeat("x", 48)} {
		if err := servers.ValidateDisplayName(name); err != nil {
			t.Errorf("ValidateDisplayName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{" lead", "trail ", strings.Repeat("x", 49), "bad\nline", "café"} {
		if err := servers.ValidateDisplayName(name); !errors.Is(err, servers.ErrInvalidDisplayName) {
			t.Errorf("ValidateDisplayName(%q) = %v, want ErrInvalidDisplayName", name, err)
		}
	}

	if err := servers.ValidatePlayers(0, 0); err != nil {
		t.Errorf("ValidatePlayers(0, 0) = %v", err)
	}
	if err := servers.ValidatePlayers(5, 0); err != nil {
		t.Errorf("ValidatePlayers(5, 0) = %v", err)
	}
	for _, pair := range [][2]int{{-1, 4}, {0, -1}, {5, 4}, {10001, 0}, {1, 10001}} {
		if err := servers.ValidatePlayers(pair[0], pair[1]); !errors.Is(err, servers.ErrInvalidPlayers) {
			t.Errorf("ValidatePlayers(%d, %d) = %v, want ErrInvalidPlayers", pair[0], pair[1], err)
		}
	}

	if err := servers.ValidateServerID("s_abcd1234"); err != nil {
		t.Errorf("ValidateServerID valid failed: %v", err)
	}
	for _, id := range []string{"", "s_", "s_a", "p_abcd", "s_ABCD", "s_ab-cd", "s_" + strings.Repeat("a", 47)} {
		if err := servers.ValidateServerID(id); !errors.Is(err, servers.ErrInvalidServerID) {
			t.Errorf("ValidateServerID(%q) = %v, want ErrInvalidServerID", id, err)
		}
	}

	for _, raw := range []string{"203.0.113.5", "203.0.113.5:54321", "[::ffff:203.0.113.5]:54321"} {
		ip, err := servers.ParseClientIP(raw)
		if err != nil || ip != netip.MustParseAddr("203.0.113.5") {
			t.Errorf("ParseClientIP(%q) = %v, %v", raw, ip, err)
		}
	}
	for _, raw := range []string{"", "nope", "::1", "[2001:db8::1]:443"} {
		if _, err := servers.ParseClientIP(raw); !errors.Is(err, servers.ErrIPv4Required) {
			t.Errorf("ParseClientIP(%q) = %v, want ErrIPv4Required", raw, err)
		}
	}

	src := netip.MustParseAddr("198.51.100.10")
	if lan, direct, err := servers.ClassifyAddress("198.51.100.10", src); err != nil || !direct || lan != "" {
		t.Errorf("ClassifyAddress direct WAN = %q, %v, %v", lan, direct, err)
	}
	for _, priv := range []string{"10.0.0.5", "172.16.1.2", "192.168.1.10"} {
		if lan, direct, err := servers.ClassifyAddress(priv, src); err != nil || direct || lan != priv {
			t.Errorf("ClassifyAddress(%q) = %q, %v, %v", priv, lan, direct, err)
		}
	}
	for _, bad := range []string{"198.51.100.11", "127.0.0.1", "0.0.0.0", "169.254.1.1", "224.0.0.1", "::1", "192.168.1.10:6869", "not-an-ip"} {
		if _, _, err := servers.ClassifyAddress(bad, src); !errors.Is(err, servers.ErrInvalidAddress) {
			t.Errorf("ClassifyAddress(%q) = %v, want ErrInvalidAddress", bad, err)
		}
	}
}

func TestDirectWANAndNATClassification(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestService("p_1", "p_2")

	// Direct WAN server (public IP matches source IP).
	publicIP := netip.MustParseAddr("198.51.100.10")
	reg, err := svc.RegisterServer(ctx, "p_1", publicIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "198.51.100.10", Port: 6869, DisplayName: "Public Host", Region: "na-east",
	})
	if err != nil {
		t.Fatalf("RegisterServer direct WAN: %v", err)
	}
	if reg.Reach != "wan" || reg.WANAddress != "198.51.100.10" || reg.WANPort != 6869 || reg.LANAddress != "" || reg.Port != 0 {
		t.Fatalf("unexpected direct WAN registration: %+v", reg)
	}

	// Direct WAN rejects mismatched wan_port.
	badWANPort := 7000
	if _, err := svc.RegisterServer(ctx, "p_1", publicIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "198.51.100.10", Port: 6869, WANPort: &badWANPort,
	}); !errors.Is(err, servers.ErrInvalidPort) {
		t.Fatalf("mismatched wan_port: got %v, want ErrInvalidPort", err)
	}

	// Direct WAN refuses SetWANPort / ClearWANPort.
	if _, err := svc.SetWANPort(ctx, "p_1", reg.ServerID, 7000); !errors.Is(err, servers.ErrNotNATServer) {
		t.Fatalf("SetWANPort on direct WAN: got %v, want ErrNotNATServer", err)
	}
	if _, err := svc.ClearWANPort(ctx, "p_1", reg.ServerID); !errors.Is(err, servers.ErrNotNATServer) {
		t.Fatalf("ClearWANPort on direct WAN: got %v, want ErrNotNATServer", err)
	}

	// NAT server starts LAN-only.
	homeIP := netip.MustParseAddr("203.0.113.5")
	lanReg, err := svc.RegisterServer(ctx, "p_2", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869, DisplayName: "Home Room",
	})
	if err != nil {
		t.Fatalf("RegisterServer LAN: %v", err)
	}
	if lanReg.Reach != "lan" || lanReg.LANAddress != "192.168.1.10" || lanReg.Port != 6869 || lanReg.WANPort != 0 {
		t.Fatalf("unexpected LAN registration: %+v", lanReg)
	}

	// Stranger sees only the direct WAN server.
	stranger := netip.MustParseAddr("198.51.100.99")
	list, err := svc.SearchServers(ctx, stranger, servers.SearchQuery{Service: "townsweep.1"})
	if err != nil {
		t.Fatalf("SearchServers stranger: %v", err)
	}
	if len(list) != 1 || list[0].ServerID != reg.ServerID || list[0].Address != "198.51.100.10" || list[0].Reach != "wan" {
		t.Fatalf("stranger list = %+v", list)
	}

	// Same home IP sees LAN server first, then WAN server.
	homeList, err := svc.SearchServers(ctx, homeIP, servers.SearchQuery{Service: "townsweep.1"})
	if err != nil {
		t.Fatalf("SearchServers home: %v", err)
	}
	if len(homeList) != 2 || homeList[0].ServerID != lanReg.ServerID || homeList[0].Reach != "lan" || homeList[0].Address != "192.168.1.10" {
		t.Fatalf("home list = %+v", homeList)
	}
}

func TestDualLANMachinesHeartbeatAndWANPort(t *testing.T) {
	ctx := context.Background()
	svc, _, _, clk := newTestService("p_1", "p_2")
	homeIP := netip.MustParseAddr("203.0.113.5")

	// Two machines on the same home LAN and same port get separate IDs.
	r1, err := svc.RegisterServer(ctx, "p_1", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869, DisplayName: "Host A", Players: 1, MaxPlayers: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.RegisterServer(ctx, "p_2", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.11", Port: 6869, DisplayName: "Host B", Players: 2, MaxPlayers: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r1.ServerID == r2.ServerID {
		t.Fatalf("duplicate server IDs for distinct LAN hosts: %s", r1.ServerID)
	}

	// Enable WAN port on Host A.
	wanReg, err := svc.SetWANPort(ctx, "p_1", r1.ServerID, 7000)
	if err != nil {
		t.Fatalf("SetWANPort: %v", err)
	}
	if wanReg.Reach != "lan+wan" || wanReg.WANAddress != "203.0.113.5" || wanReg.WANPort != 7000 || wanReg.LANAddress != "192.168.1.10" {
		t.Fatalf("SetWANPort got %+v", wanReg)
	}

	// Another player cannot change Host A's WAN port.
	if _, err := svc.SetWANPort(ctx, "p_2", r1.ServerID, 7001); !errors.Is(err, servers.ErrNotOwner) {
		t.Fatalf("SetWANPort non-owner: got %v, want ErrNotOwner", err)
	}

	// Heartbeat refresh without wan_port preserves wan_port = 7000 and keeps server_id.
	clk.Advance(30 * time.Second)
	refreshed, err := svc.RegisterServer(ctx, "p_1", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869, DisplayName: "Host A+", Players: 3, MaxPlayers: 4, Region: "na-west",
	})
	if err != nil {
		t.Fatalf("heartbeat refresh: %v", err)
	}
	if refreshed.ServerID != r1.ServerID || refreshed.Reach != "lan+wan" || refreshed.WANPort != 7000 {
		t.Fatalf("unexpected refreshed state: %+v", refreshed)
	}

	// External client sees Host A at 203.0.113.5:7000 (wan), and does not see Host B.
	extList, err := svc.SearchServers(ctx, netip.MustParseAddr("198.51.100.77"), servers.SearchQuery{Service: "townsweep.1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(extList) != 1 || extList[0].Address != "203.0.113.5" || extList[0].Port != 7000 || extList[0].Reach != "wan" || extList[0].DisplayName != "Host A+" {
		t.Fatalf("external search = %+v", extList)
	}

	// Same-LAN client gets Host A's LAN address and internal port (NAT loopback avoidance).
	lanList, err := svc.SearchServers(ctx, homeIP, servers.SearchQuery{Service: "townsweep.1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(lanList) != 2 || lanList[0].ServerID != r1.ServerID || lanList[0].Address != "192.168.1.10" || lanList[0].Port != 6869 || lanList[0].Reach != "lan" {
		t.Fatalf("same-LAN search = %+v", lanList)
	}

	// Clear WAN port returns to LAN-only.
	cleared, err := svc.ClearWANPort(ctx, "p_1", r1.ServerID)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Reach != "lan" || cleared.WANPort != 0 {
		t.Fatalf("ClearWANPort got %+v", cleared)
	}
	extList, err = svc.SearchServers(ctx, netip.MustParseAddr("198.51.100.77"), servers.SearchQuery{Service: "townsweep.1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(extList) != 0 {
		t.Fatalf("expected 0 external listings after clear, got %+v", extList)
	}

	// Optional wan_port directly on RegisterServer.
	wp := 7777
	withWP, err := svc.RegisterServer(ctx, "p_1", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869, WANPort: &wp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if withWP.Reach != "lan+wan" || withWP.WANPort != 7777 {
		t.Fatalf("RegisterServer with WANPort got %+v", withWP)
	}
}

func TestOwnershipLeaseExpiryAndLimit(t *testing.T) {
	ctx := context.Background()
	svc, _, _, clk := newTestService("p_1", "p_2")
	homeIP := netip.MustParseAddr("203.0.113.5")

	r1, err := svc.RegisterServer(ctx, "p_1", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Another player cannot take over an active endpoint.
	if _, err := svc.RegisterServer(ctx, "p_2", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869,
	}); !errors.Is(err, servers.ErrServerInUse) {
		t.Fatalf("takeover while active: got %v, want ErrServerInUse", err)
	}

	// Another player cannot delete it.
	if err := svc.DeleteServer(ctx, "p_2", r1.ServerID); !errors.Is(err, servers.ErrNotOwner) {
		t.Fatalf("delete by non-owner: got %v, want ErrNotOwner", err)
	}

	// Advance past lease expiry (90s); takeover succeeds with a new ID.
	clk.Advance(servers.LeaseDuration + time.Second)
	r2, err := svc.RegisterServer(ctx, "p_2", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869,
	})
	if err != nil {
		t.Fatalf("takeover after expiry: %v", err)
	}
	if r2.ServerID == r1.ServerID {
		t.Fatalf("expired takeover reused old server ID %s", r1.ServerID)
	}

	// Old owner cannot delete the new owner's endpoint via old ID.
	if err := svc.DeleteServer(ctx, "p_1", r1.ServerID); !errors.Is(err, servers.ErrServerNotFound) {
		t.Fatalf("delete old expired ID: got %v, want ErrServerNotFound", err)
	}

	// Per-player limit (MaxServersPerPlayer = 4).
	for i := 0; i < servers.MaxServersPerPlayer; i++ {
		if _, err := svc.RegisterServer(ctx, "p_1", homeIP, servers.RegisterRequest{
			Service: "townsweep.1", Address: fmt.Sprintf("192.168.2.%d", i+1), Port: 6869,
		}); err != nil {
			t.Fatalf("server %d: %v", i, err)
		}
	}
	if _, err := svc.RegisterServer(ctx, "p_1", homeIP, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.2.99", Port: 6869,
	}); !errors.Is(err, servers.ErrServerLimit) {
		t.Fatalf("exceeding limit: got %v, want ErrServerLimit", err)
	}
}

func TestSearchFiltersSortingCapAndRemovePlayer(t *testing.T) {
	ctx := context.Background()
	svc, _, _, clk := newTestService("p_1", "p_2")

	ip1 := netip.MustParseAddr("198.51.100.1")
	ip2 := netip.MustParseAddr("198.51.100.2")
	home := netip.MustParseAddr("203.0.113.5")

	// Register two direct WAN servers and two NAT servers (one with WAN port).
	if _, err := svc.RegisterServer(ctx, "p_1", ip1, servers.RegisterRequest{
		Service: "townsweep.1", Address: "198.51.100.1", Port: 6869, DisplayName: "EU Full", Players: 4, MaxPlayers: 4, Region: "eu",
	}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if _, err := svc.RegisterServer(ctx, "p_1", ip2, servers.RegisterRequest{
		Service: "townsweep.1", Address: "198.51.100.2", Port: 6869, DisplayName: "Alice EU Room", Players: 2, MaxPlayers: 4, Region: "eu",
	}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if _, err := svc.RegisterServer(ctx, "p_2", home, servers.RegisterRequest{
		Service: "townsweep.1", Address: "192.168.1.10", Port: 6869, DisplayName: "Home Alice", Players: 1, MaxPlayers: 4, Region: "na-west",
	}); err != nil {
		t.Fatal(err)
	}

	// Filter by region.
	euList, err := svc.SearchServers(ctx, home, servers.SearchQuery{Service: "townsweep.1", Region: "eu"})
	if err != nil || len(euList) != 2 {
		t.Fatalf("region=eu: %v %+v", err, euList)
	}

	// Filter by has_space.
	openList, err := svc.SearchServers(ctx, home, servers.SearchQuery{Service: "townsweep.1", Region: "eu", HasSpace: true})
	if err != nil || len(openList) != 1 || openList[0].DisplayName != "Alice EU Room" {
		t.Fatalf("has_space: %v %+v", err, openList)
	}

	// Filter by q (case-insensitive substring with trimming); LAN appears first.
	qList, err := svc.SearchServers(ctx, home, servers.SearchQuery{Service: "townsweep.1", Query: "  ALICE "})
	if err != nil || len(qList) != 2 || qList[0].Reach != "lan" || qList[1].Reach != "wan" {
		t.Fatalf("q=ALICE: %v %+v", err, qList)
	}

	// RemovePlayer cleans up p_1's servers.
	if err := svc.RemovePlayer(ctx, "p_1"); err != nil {
		t.Fatalf("RemovePlayer: %v", err)
	}
	after, err := svc.SearchServers(ctx, home, servers.SearchQuery{Service: "townsweep.1"})
	if err != nil || len(after) != 1 || after[0].DisplayName != "Home Alice" {
		t.Fatalf("after RemovePlayer: %v %+v", err, after)
	}
}

func TestSearchCapAt100(t *testing.T) {
	ctx := context.Background()
	ids := make([]string, 30)
	for i := range ids {
		ids[i] = fmt.Sprintf("p_%d", i)
	}
	svc, _, _, _ := newTestService(ids...)
	home := netip.MustParseAddr("203.0.113.5")
	for i := 0; i < 110; i++ {
		owner := ids[i%len(ids)]
		_, err := svc.RegisterServer(ctx, owner, home, servers.RegisterRequest{
			Service: "townsweep.1", Address: fmt.Sprintf("10.0.%d.%d", i/250, (i%250)+1), Port: 6869,
		})
		if err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}
	list, err := svc.SearchServers(ctx, home, servers.SearchQuery{Service: "townsweep.1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != servers.MaxSearchResults {
		t.Fatalf("got %d results, want %d", len(list), servers.MaxSearchResults)
	}
}

func TestConcurrentRegistrationRace(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _ := newTestService("p_1", "p_2")
	home := netip.MustParseAddr("203.0.113.5")

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, owner := range []string{"p_1", "p_2"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, err := svc.RegisterServer(ctx, id, home, servers.RegisterRequest{
				Service: "townsweep.1", Address: "192.168.1.10", Port: 6869,
			})
			errs <- err
		}(owner)
	}
	wg.Wait()
	close(errs)

	var okCount, inUseCount int
	for err := range errs {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, servers.ErrServerInUse):
			inUseCount++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if okCount != 1 || inUseCount != 1 {
		t.Fatalf("got ok=%d inUse=%d, want 1 and 1", okCount, inUseCount)
	}
}
