// Package egress restricts the addresses a client may connect to.
//
// [Policy.Control] plugs into [net.Dialer] and rejects loopback, link-local,
// reserved and, unless allowed, private destinations after name resolution.
// A gRPC client takes it through grpcclient.WithEgressPolicy. An HTTP client
// sets it in the dialer of its transport and turns the proxy off, since with a
// proxy the dialer checks the proxy address instead of the target:
//
//	d := &net.Dialer{ControlContext: p.Control}
//	t := &http.Transport{DialContext: d.DialContext, Proxy: nil}
package egress

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"syscall"
)

// ErrDenied is returned, wrapped, when the policy refuses an address.
var ErrDenied = errors.New("egress: address not allowed")

// Policy decides which outgoing connections are permitted.
// The zero value allows public addresses on any port.
type Policy struct {
	// AllowPrivate permits private ranges: 10.0.0.0/8, 172.16.0.0/12,
	// 192.168.0.0/16, 100.64.0.0/10 and fc00::/7.
	AllowPrivate bool

	// Allow lists prefixes that are permitted even if they are private
	// or forbidden.
	Allow []netip.Prefix

	// Ports limits destination ports, Allow included. Empty means any port.
	Ports []uint16
}

var (
	nat64 = netip.MustParsePrefix("64:ff9b::/96")

	private = parsePrefixes(
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"100.64.0.0/10",
		"fc00::/7",
	)

	forbidden = parsePrefixes(
		"0.0.0.0/8",
		"127.0.0.0/8",
		"169.254.0.0/16",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.88.99.0/24",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"224.0.0.0/4",
		"240.0.0.0/4",
		"::/128",
		"::1/128",
		"100::/64",
		"2001::/23",
		"2001:db8::/32",
		"2002::/16",
		"64:ff9b:1::/48",
		"fe80::/10",
		"fec0::/10",
		"ff00::/8",
	)
)

func parsePrefixes(s ...string) []netip.Prefix {
	p := make([]netip.Prefix, len(s))
	for i, v := range s {
		p[i] = netip.MustParsePrefix(v)
	}

	return p
}

// Control is a [net.Dialer.ControlContext] function that returns an error
// wrapping [ErrDenied] when address is not permitted.
func (p Policy) Control(_ context.Context, _, address string, _ syscall.RawConn) error {
	if !p.permits(address) {
		return fmt.Errorf("%w: %s", ErrDenied, address)
	}

	return nil
}

func (p Policy) permits(address string) bool {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return false
	}

	if len(p.Ports) > 0 && !slices.Contains(p.Ports, ap.Port()) {
		return false
	}

	orig := ap.Addr().WithZone("")

	addr := unwrap(orig)
	if matches(p.Allow, orig) || matches(p.Allow, addr) {
		return true
	}

	if matches(private, addr) {
		return p.AllowPrivate
	}

	return !matches(forbidden, addr)
}

// unwrap returns the IPv4 address embedded in an IPv4-mapped or NAT64 address.
func unwrap(a netip.Addr) netip.Addr {
	a = a.Unmap()
	if a.Is6() && nat64.Contains(a) {
		b := a.As16()

		return netip.AddrFrom4([4]byte(b[12:]))
	}

	return a
}

func matches(prefixes []netip.Prefix, a netip.Addr) bool {
	return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(a) })
}
