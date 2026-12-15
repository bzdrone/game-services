package store

import (
	"context"
	"fmt"
	"time"
)

// Server is a registered game server listing.
type Server struct {
	ID           string
	OwnerID      string
	Service      string
	PublicIP     string
	LANAddress   string
	Port         int
	WANPort      int
	DisplayName  string
	Players      int
	MaxPlayers   int
	Region       string
	RegisteredAt time.Time
	ExpiresAt    time.Time
}

// ServerRef identifies a server for lookup and cleanup from a player's
// partition.
type ServerRef struct {
	ID          string
	OwnerID     string
	Service     string
	EndpointKey string
	ExpiresAt   time.Time
}

// EndpointKey returns the sort key identifying one server endpoint within a
// service partition.
func EndpointKey(publicIP, lanAddress string, port int) string {
	return fmt.Sprintf("EP#%s#%s#%d", publicIP, lanAddress, port)
}

// Servers is the storage the server browser needs.
type Servers interface {
	// LoadServerByEndpoint returns ErrNotFound if no item exists at that
	// service and endpoint key.
	LoadServerByEndpoint(ctx context.Context, service, endpointKey string) (Server, error)
	// LoadServerByID returns ErrNotFound if no listing with serverID exists.
	LoadServerByID(ctx context.Context, serverID string) (Server, error)
	// SaveServer stores s as the listing for its endpoint, along with its ID
	// lookup and player membership. When previousID is non-empty, it requires
	// the existing endpoint listing to have ID == previousID and the same
	// owner. When previousID is empty, it requires no listing or an expired
	// listing at now. Returns ErrConflict if the condition fails.
	SaveServer(ctx context.Context, s Server, previousID string, now time.Time) error
	// UpdateServerWANPort updates WANPort on an active listing matching
	// s.ID and s.OwnerID. Returns ErrConflict if missing, owned by another
	// player, or expired at now.
	UpdateServerWANPort(ctx context.Context, s Server, now time.Time) error
	// ListServiceServers returns up to limit server listings for service.
	ListServiceServers(ctx context.Context, service string, limit int) ([]Server, error)
	// ListPlayerServers returns the server references recorded for playerID.
	ListPlayerServers(ctx context.Context, playerID string) ([]ServerRef, error)
	// DeleteServer removes the endpoint listing if its ID still matches ref.ID,
	// and removes the ID lookup and player membership.
	DeleteServer(ctx context.Context, ref ServerRef) error
}
