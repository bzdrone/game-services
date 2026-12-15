// Package servers implements the game server browser: registering servers,
// managing NAT WAN port-forwarding exposure, and searching reachable servers.
package servers

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"gameservices/internal/store"
)

const (
	// LeaseDuration is how long a server listing stays active after its last
	// registration.
	LeaseDuration = 90 * time.Second
	// RefreshInterval is the recommended heartbeat interval for running
	// servers.
	RefreshInterval = 30 * time.Second
	// MaxServersPerPlayer is the maximum number of active servers one player
	// identity may have registered at once.
	MaxServersPerPlayer = 4
	// MaxSearchScan bounds how many listings are read from one service
	// partition per search request.
	MaxSearchScan = 500
	// MaxSearchResults caps how many listings one search request returns.
	MaxSearchResults = 100
	// MaxQueryLen is the maximum trimmed length of a search query string.
	MaxQueryLen = 48

	attempts = 3
)

var (
	// ErrInvalidService means the service name breaks the naming rules.
	ErrInvalidService = errors.New("invalid service")
	// ErrInvalidAddress means the reported server address is not valid.
	ErrInvalidAddress = errors.New("servers: invalid address")
	// ErrIPv4Required means the client connected over a non-IPv4 address.
	ErrIPv4Required = errors.New("servers: IPv4 client address required")
	// ErrInvalidPort means a port number is outside 1–65535 or invalid here.
	ErrInvalidPort = errors.New("invalid port")
	// ErrInvalidDisplayName means the server display name breaks the rules.
	ErrInvalidDisplayName = errors.New("invalid display name")
	// ErrInvalidPlayers means player counts are invalid.
	ErrInvalidPlayers = errors.New("invalid player counts")
	// ErrInvalidRegion means the region code is not in ValidRegions.
	ErrInvalidRegion = errors.New("servers: invalid region")
	// ErrInvalidServerID means a server ID is malformed.
	ErrInvalidServerID = errors.New("servers: invalid server ID")
	// ErrInvalidQuery means search query parameters are malformed.
	ErrInvalidQuery = errors.New("servers: invalid search query")
	// ErrPlayerNotFound means the player was deleted after the token was issued.
	ErrPlayerNotFound = errors.New("servers: player not found")
	// ErrServerNotFound means no active server exists with that ID.
	ErrServerNotFound = errors.New("servers: server not found")
	// ErrNotOwner means another player owns the server.
	ErrNotOwner = errors.New("servers: not server owner")
	// ErrNotNATServer means WAN port management was requested on a direct WAN server.
	ErrNotNATServer = errors.New("servers: server is already direct WAN")
	// ErrServerInUse means another player currently holds an active lease on the endpoint.
	ErrServerInUse = errors.New("servers: endpoint already registered by another player")
	// ErrServerLimit means the player already has MaxServersPerPlayer active servers.
	ErrServerLimit = errors.New("servers: active server limit reached")
)

// PlayerLoader checks that a player identity still exists.
type PlayerLoader interface {
	LoadPlayer(ctx context.Context, playerID string) (store.Player, error)
}

// Service manages game server registrations and searches.
type Service struct {
	store   store.Servers
	players PlayerLoader
	now     func() time.Time
}

// NewService returns a server browser Service. now may be nil to use the
// system clock.
func NewService(st store.Servers, players PlayerLoader, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, players: players, now: now}
}

// RegisterRequest carries a game server's registration or heartbeat details.
type RegisterRequest struct {
	Service     string
	Address     string
	Port        int
	WANPort     *int
	DisplayName string
	Players     int
	MaxPlayers  int
	Region      string
}

// Registration describes a registered server's state and lease.
type Registration struct {
	ServerID     string
	Service      string
	Reach        string
	LANAddress   string
	Port         int
	WANAddress   string
	WANPort      int
	ExpiresAt    time.Time
	RefreshAfter int
}

// SearchQuery filters reachable servers for one service.
type SearchQuery struct {
	Service  string
	Region   string
	HasSpace bool
	Query    string
}

// Listing is a single reachable server returned to a searching client.
type Listing struct {
	ServerID     string
	DisplayName  string
	Address      string
	Port         int
	Reach        string
	Players      int
	MaxPlayers   int
	Region       string
	registeredAt time.Time
}

// RegisterServer creates or refreshes a server listing for ownerID.
func (s *Service) RegisterServer(ctx context.Context, ownerID string, sourceIP netip.Addr, req RegisterRequest) (Registration, error) {
	if err := ValidateService(req.Service); err != nil {
		return Registration{}, err
	}
	if !sourceIP.Is4() {
		return Registration{}, ErrIPv4Required
	}
	lanAddr, directWAN, err := ClassifyAddress(req.Address, sourceIP)
	if err != nil {
		return Registration{}, err
	}
	if err := ValidatePort(req.Port); err != nil {
		return Registration{}, err
	}
	if req.WANPort != nil {
		if err := ValidatePort(*req.WANPort); err != nil {
			return Registration{}, err
		}
		if directWAN && *req.WANPort != req.Port {
			return Registration{}, ErrInvalidPort
		}
	}
	if err := ValidateDisplayName(req.DisplayName); err != nil {
		return Registration{}, err
	}
	if err := ValidatePlayers(req.Players, req.MaxPlayers); err != nil {
		return Registration{}, err
	}
	if req.Region != "" && !IsValidRegion(req.Region) {
		return Registration{}, ErrInvalidRegion
	}

	if _, err := s.players.LoadPlayer(ctx, ownerID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Registration{}, ErrPlayerNotFound
		}
		return Registration{}, err
	}

	publicIP := sourceIP.String()
	ep := store.EndpointKey(publicIP, lanAddr, req.Port)

	for attempt := 1; ; attempt++ {
		now := s.now().UTC()
		existing, err := s.store.LoadServerByEndpoint(ctx, req.Service, ep)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return Registration{}, err
		}

		var (
			previousID   string
			serverID     string
			registeredAt time.Time
			wanPort      int
		)
		if err == nil && existing.ExpiresAt.After(now) {
			if existing.OwnerID != ownerID {
				return Registration{}, ErrServerInUse
			}
			previousID = existing.ID
			serverID = existing.ID
			registeredAt = existing.RegisteredAt
			if directWAN {
				wanPort = req.Port
			} else if req.WANPort != nil {
				wanPort = *req.WANPort
			} else {
				wanPort = existing.WANPort
			}
		} else {
			if err := s.enforceLimitAndCleanExpired(ctx, ownerID, now, ep); err != nil {
				return Registration{}, err
			}
			serverID, err = newServerID()
			if err != nil {
				return Registration{}, err
			}
			registeredAt = now
			if directWAN {
				wanPort = req.Port
			} else if req.WANPort != nil {
				wanPort = *req.WANPort
			}
		}

		srv := store.Server{
			ID:           serverID,
			OwnerID:      ownerID,
			Service:      req.Service,
			PublicIP:     publicIP,
			LANAddress:   lanAddr,
			Port:         req.Port,
			WANPort:      wanPort,
			DisplayName:  req.DisplayName,
			Players:      req.Players,
			MaxPlayers:   req.MaxPlayers,
			Region:       req.Region,
			RegisteredAt: registeredAt,
			ExpiresAt:    now.Add(LeaseDuration),
		}
		err = s.store.SaveServer(ctx, srv, previousID, now)
		if errors.Is(err, store.ErrConflict) && attempt < attempts {
			continue
		}
		if errors.Is(err, store.ErrConflict) {
			return Registration{}, ErrServerInUse
		}
		if err != nil {
			return Registration{}, err
		}
		return toRegistration(srv), nil
	}
}

func (s *Service) enforceLimitAndCleanExpired(ctx context.Context, ownerID string, now time.Time, currentEP string) error {
	refs, err := s.store.ListPlayerServers(ctx, ownerID)
	if err != nil {
		return err
	}
	active := 0
	for _, ref := range refs {
		if ref.ExpiresAt.After(now) {
			active++
			continue
		}
		if ref.EndpointKey != currentEP {
			_ = s.store.DeleteServer(ctx, ref)
		}
	}
	if active >= MaxServersPerPlayer {
		return ErrServerLimit
	}
	return nil
}

// SetWANPort enables WAN listing on port for a NAT'd server owned by ownerID.
func (s *Service) SetWANPort(ctx context.Context, ownerID, serverID string, port int) (Registration, error) {
	if err := ValidateServerID(serverID); err != nil {
		return Registration{}, err
	}
	if err := ValidatePort(port); err != nil {
		return Registration{}, err
	}
	return s.updateWANPort(ctx, ownerID, serverID, port)
}

// ClearWANPort disables WAN listing for a NAT'd server owned by ownerID,
// returning it to LAN-only.
func (s *Service) ClearWANPort(ctx context.Context, ownerID, serverID string) (Registration, error) {
	if err := ValidateServerID(serverID); err != nil {
		return Registration{}, err
	}
	return s.updateWANPort(ctx, ownerID, serverID, 0)
}

func (s *Service) updateWANPort(ctx context.Context, ownerID, serverID string, wanPort int) (Registration, error) {
	for attempt := 1; ; attempt++ {
		now := s.now().UTC()
		srv, err := s.store.LoadServerByID(ctx, serverID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !srv.ExpiresAt.After(now)) {
			return Registration{}, ErrServerNotFound
		}
		if err != nil {
			return Registration{}, err
		}
		if srv.OwnerID != ownerID {
			return Registration{}, ErrNotOwner
		}
		if srv.LANAddress == "" {
			return Registration{}, ErrNotNATServer
		}
		srv.WANPort = wanPort
		err = s.store.UpdateServerWANPort(ctx, srv, now)
		if errors.Is(err, store.ErrConflict) && attempt < attempts {
			continue
		}
		if errors.Is(err, store.ErrConflict) {
			return Registration{}, ErrServerNotFound
		}
		if err != nil {
			return Registration{}, err
		}
		return toRegistration(srv), nil
	}
}

// DeleteServer removes a server owned by ownerID.
func (s *Service) DeleteServer(ctx context.Context, ownerID, serverID string) error {
	if err := ValidateServerID(serverID); err != nil {
		return err
	}
	now := s.now().UTC()
	srv, err := s.store.LoadServerByID(ctx, serverID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !srv.ExpiresAt.After(now)) {
		return ErrServerNotFound
	}
	if err != nil {
		return err
	}
	if srv.OwnerID != ownerID {
		return ErrNotOwner
	}
	return s.store.DeleteServer(ctx, store.ServerRef{
		ID:          srv.ID,
		OwnerID:     srv.OwnerID,
		Service:     srv.Service,
		EndpointKey: store.EndpointKey(srv.PublicIP, srv.LANAddress, srv.Port),
		ExpiresAt:   srv.ExpiresAt,
	})
}

// SearchServers returns active servers for q.Service that requesterIP can join.
func (s *Service) SearchServers(ctx context.Context, requesterIP netip.Addr, q SearchQuery) ([]Listing, error) {
	if err := ValidateService(q.Service); err != nil {
		return nil, err
	}
	if !requesterIP.Is4() {
		return nil, ErrIPv4Required
	}
	if q.Region != "" && !IsValidRegion(q.Region) {
		return nil, ErrInvalidRegion
	}
	trimmed := strings.TrimSpace(q.Query)
	if len(trimmed) > MaxQueryLen {
		return nil, ErrInvalidQuery
	}
	queryLower := strings.ToLower(trimmed)

	raw, err := s.store.ListServiceServers(ctx, q.Service, MaxSearchScan)
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	requesterStr := requesterIP.String()
	out := make([]Listing, 0)
	for _, srv := range raw {
		if !srv.ExpiresAt.After(now) {
			continue
		}
		var (
			addr  string
			port  int
			reach string
		)
		if srv.LANAddress != "" && srv.PublicIP == requesterStr {
			addr = srv.LANAddress
			port = srv.Port
			reach = "lan"
		} else if srv.WANPort > 0 {
			addr = srv.PublicIP
			port = srv.WANPort
			reach = "wan"
		} else {
			continue
		}

		if q.Region != "" && srv.Region != q.Region {
			continue
		}
		if q.HasSpace && (srv.MaxPlayers <= 0 || srv.Players >= srv.MaxPlayers) {
			continue
		}
		if queryLower != "" && !strings.Contains(strings.ToLower(srv.DisplayName), queryLower) {
			continue
		}

		out = append(out, Listing{
			ServerID:     srv.ID,
			DisplayName:  srv.DisplayName,
			Address:      addr,
			Port:         port,
			Reach:        reach,
			Players:      srv.Players,
			MaxPlayers:   srv.MaxPlayers,
			Region:       srv.Region,
			registeredAt: srv.RegisteredAt,
		})
	}

	slices.SortFunc(out, func(a, b Listing) int {
		if a.Reach != b.Reach {
			if a.Reach == "lan" {
				return -1
			}
			return 1
		}
		if a.Players != b.Players {
			if a.Players > b.Players {
				return -1
			}
			return 1
		}
		if !a.registeredAt.Equal(b.registeredAt) {
			if a.registeredAt.Before(b.registeredAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ServerID, b.ServerID)
	})

	if len(out) > MaxSearchResults {
		out = out[:MaxSearchResults]
	}
	return out, nil
}

// RemovePlayer deletes all servers registered by playerID.
func (s *Service) RemovePlayer(ctx context.Context, playerID string) error {
	refs, err := s.store.ListPlayerServers(ctx, playerID)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if err := s.store.DeleteServer(ctx, ref); err != nil {
			return err
		}
	}
	return nil
}

func toRegistration(srv store.Server) Registration {
	reg := Registration{
		ServerID:     srv.ID,
		Service:      srv.Service,
		ExpiresAt:    srv.ExpiresAt,
		RefreshAfter: int(RefreshInterval.Seconds()),
	}
	switch {
	case srv.LANAddress == "":
		reg.Reach = "wan"
		reg.WANAddress = srv.PublicIP
		reg.WANPort = srv.WANPort
	case srv.WANPort > 0:
		reg.Reach = "lan+wan"
		reg.LANAddress = srv.LANAddress
		reg.Port = srv.Port
		reg.WANAddress = srv.PublicIP
		reg.WANPort = srv.WANPort
	default:
		reg.Reach = "lan"
		reg.LANAddress = srv.LANAddress
		reg.Port = srv.Port
	}
	return reg
}

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func newServerID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "s_" + strings.ToLower(idEncoding.EncodeToString(b)), nil
}
