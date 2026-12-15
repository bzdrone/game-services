package servers

import (
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
)

// ValidRegions lists the accepted coarse gaming region codes.
var ValidRegions = []string{
	"na-west",
	"na-east",
	"sa",
	"eu",
	"me",
	"af",
	"as-east",
	"as-south",
	"oc",
}

// IsValidRegion reports whether region is one of the defined broad regions.
func IsValidRegion(region string) bool {
	return slices.Contains(ValidRegions, region)
}

// ValidateService checks that service is 3–48 characters of [a-z0-9._-],
// starts and ends with [a-z0-9], and does not contain "..".
func ValidateService(s string) error {
	if len(s) < 3 || len(s) > 48 {
		return fmt.Errorf("%w: must be 3 to 48 characters", ErrInvalidService)
	}
	if !isLowerAlnum(s[0]) || !isLowerAlnum(s[len(s)-1]) {
		return fmt.Errorf("%w: must start and end with a lowercase letter or digit", ErrInvalidService)
	}
	if strings.Contains(s, "..") {
		return fmt.Errorf("%w: must not contain '..'", ErrInvalidService)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isLowerAlnum(c) && c != '.' && c != '-' && c != '_' {
			return fmt.Errorf("%w: only lowercase letters, digits, '.', '-' and '_' are allowed", ErrInvalidService)
		}
	}
	return nil
}

// ValidatePort checks that port is a valid TCP/UDP port (1–65535).
func ValidatePort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: must be between 1 and 65535", ErrInvalidPort)
	}
	return nil
}

// ValidateDisplayName checks that name is empty or 1–48 printable ASCII
// characters with no leading or trailing space.
func ValidateDisplayName(name string) error {
	if name == "" {
		return nil
	}
	if len(name) > 48 {
		return fmt.Errorf("%w: must be at most 48 characters", ErrInvalidDisplayName)
	}
	if name[0] == ' ' || name[len(name)-1] == ' ' {
		return fmt.Errorf("%w: must not start or end with a space", ErrInvalidDisplayName)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 0x20 || c > 0x7e {
			return fmt.Errorf("%w: only printable ASCII characters are allowed", ErrInvalidDisplayName)
		}
	}
	return nil
}

// ValidatePlayers checks player and max-player counts. maxPlayers == 0 means
// the maximum is unspecified.
func ValidatePlayers(players, maxPlayers int) error {
	if players < 0 || players > 10000 {
		return fmt.Errorf("%w: players must be between 0 and 10000", ErrInvalidPlayers)
	}
	if maxPlayers < 0 || maxPlayers > 10000 {
		return fmt.Errorf("%w: max_players must be between 0 and 10000", ErrInvalidPlayers)
	}
	if maxPlayers > 0 && players > maxPlayers {
		return fmt.Errorf("%w: players cannot exceed max_players", ErrInvalidPlayers)
	}
	return nil
}

// ValidateServerID checks that id starts with "s_", is 4–48 characters long,
// and contains only lowercase letters, digits and '_'.
func ValidateServerID(id string) error {
	if len(id) < 4 || len(id) > 48 || !strings.HasPrefix(id, "s_") {
		return ErrInvalidServerID
	}
	for i := 2; i < len(id); i++ {
		c := id[i]
		if !isLowerAlnum(c) && c != '_' {
			return ErrInvalidServerID
		}
	}
	return nil
}

// ParseClientIP extracts an IPv4 address from raw (either a bare IP from API
// Gateway's SourceIP or host:port from net/http), unmapping IPv4-mapped IPv6.
func ParseClientIP(raw string) (netip.Addr, error) {
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, ErrIPv4Required
	}
	addr = addr.Unmap()
	if !addr.Is4() {
		return netip.Addr{}, ErrIPv4Required
	}
	return addr, nil
}

// ClassifyAddress checks the IPv4 address reported by a game server against
// the HTTP request's source IP. A public IP matching sourceIP is direct WAN;
// an RFC 1918 private IPv4 is NAT'd (LAN); anything else is rejected.
func ClassifyAddress(reported string, sourceIP netip.Addr) (lanAddr string, directWAN bool, err error) {
	if strings.Contains(reported, ":") {
		return "", false, ErrInvalidAddress
	}
	addr, parseErr := netip.ParseAddr(reported)
	if parseErr != nil || !addr.Is4() {
		return "", false, ErrInvalidAddress
	}
	if addr.IsPrivate() {
		return addr.String(), false, nil
	}
	if addr == sourceIP && isPublicIPv4(addr) {
		return "", true, nil
	}
	return "", false, ErrInvalidAddress
}

func isPublicIPv4(addr netip.Addr) bool {
	return addr.Is4() &&
		!addr.IsPrivate() &&
		!addr.IsLoopback() &&
		!addr.IsLinkLocalUnicast() &&
		!addr.IsLinkLocalMulticast() &&
		!addr.IsUnspecified() &&
		!addr.IsMulticast()
}

func isLowerAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}
