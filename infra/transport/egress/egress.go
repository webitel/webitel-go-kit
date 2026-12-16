// Package egress keeps connections to tenant-set targets away from internal addresses.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

var ErrDenied = errors.New("egress: address not allowed")

// Policy allows public addresses on any port when zero.
type Policy struct {
	// AllowPrivate permits private ranges: 10.0.0.0/8, 172.16.0.0/12,
	// 192.168.0.0/16, 100.64.0.0/10 and fc00::/7.
	AllowPrivate bool

	// Allow lists addresses, prefixes and host names permitted even if private
	// or forbidden. An entry with ports, such as db.internal:5432,6432 or
	// [fd00::/8]:8000-8099, permits only those ports.
	Allow []string
}

type entry struct {
	pfx   netip.Prefix
	name  string
	ports []portRange
}

type portRange struct{ lo, hi uint16 }

func (e entry) allowsPort(port uint16) bool {
	return len(e.ports) == 0 || slices.ContainsFunc(e.ports, func(r portRange) bool {
		return r.lo <= port && port <= r.hi
	})
}

// ParseAllow reads Allow entries separated by whitespace, not commas: commas
// separate the ports of an entry.
func ParseAllow(s string) ([]string, error) {
	allow := strings.Fields(s)
	if len(allow) == 0 {
		return nil, nil
	}

	if err := (Policy{Allow: allow}).Validate(); err != nil {
		return nil, err
	}

	return allow, nil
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

func (p Policy) Validate() error {
	for _, e := range p.Allow {
		if _, err := parseEntry(e); err != nil {
			return fmt.Errorf("egress: invalid Policy.Allow entry %q: %w", e, err)
		}
	}

	return nil
}

func parseEntry(e string) (entry, error) {
	if strings.ContainsFunc(e, unicode.IsSpace) {
		return entry{}, errors.New("contains spaces")
	}

	v, ports, err := splitPorts(e)
	if err != nil {
		return entry{}, err
	}

	if strings.Contains(v, "/") {
		pfx, err := parsePrefix(v)

		return entry{pfx: pfx, ports: ports}, err
	}

	if a, err := netip.ParseAddr(v); err == nil {
		if a.Zone() != "" {
			return entry{}, errors.New("address with a zone")
		}

		a = a.Unmap()

		return entry{pfx: netip.PrefixFrom(a, a.BitLen()), ports: ports}, nil
	}

	if err := checkName(v); err != nil {
		return entry{}, err
	}

	return entry{name: v, ports: ports}, nil
}

// splitPorts leaves a bare IPv6 address or prefix whole: its last group is not a port.
func splitPorts(e string) (string, []portRange, error) {
	var v, p string

	switch {
	case strings.HasPrefix(e, "["):
		i := strings.Index(e, "]:")
		if i < 0 || !strings.Contains(e[1:i], ":") {
			return "", nil, errors.New("brackets are for an IPv6 address with ports, such as [fd00::1]:443")
		}

		v, p = e[1:i], e[i+2:]
	case strings.Count(e, ":") == 1:
		i := strings.IndexByte(e, ':')
		v, p = e[:i], e[i+1:]
	default:
		return e, nil, nil
	}

	var ports []portRange

	for item := range strings.SplitSeq(p, ",") {
		lo, hi, isRange := strings.Cut(item, "-")
		if !isRange {
			hi = lo
		}

		r := portRange{lo: parsePort(lo), hi: parsePort(hi)}

		switch {
		case r.lo == 0 || r.hi == 0:
			return "", nil, fmt.Errorf("invalid port %q", item)
		case r.lo > r.hi:
			return "", nil, fmt.Errorf("port range %q runs backwards", item)
		}

		ports = append(ports, r)
	}

	return v, ports, nil
}

// parsePort returns 0 for anything but a port from 1 to 65535.
func parsePort(s string) uint16 {
	n, err := strconv.ParseUint(s, 10, 16)
	if err != nil {
		return 0
	}

	return uint16(n)
}

func parsePrefix(e string) (netip.Prefix, error) {
	pfx, err := netip.ParsePrefix(e)
	if err != nil {
		a, err := netip.ParseAddr(e[:strings.LastIndexByte(e, '/')])

		switch {
		case err != nil:
			return netip.Prefix{}, errors.New("not an IP prefix, such as 10.0.0.0/8")
		case a.Zone() != "":
			return netip.Prefix{}, errors.New("prefix with a zone")
		default:
			return netip.Prefix{}, errors.New("invalid prefix length")
		}
	}

	if pfx.Addr().Is4In6() {
		if pfx.Bits() < 96 {
			return netip.Prefix{}, errors.New("IPv4-mapped prefix shorter than /96")
		}

		pfx = netip.PrefixFrom(pfx.Addr().Unmap(), pfx.Bits()-96)
	}

	if pfx != pfx.Masked() {
		return netip.Prefix{}, fmt.Errorf("bits set past the prefix length; write %s", pfx.Masked())
	}

	return pfx, nil
}

// checkName rejects names ending in a number: resolvers read them as IPv4.
func checkName(e string) error {
	labels := strings.Split(strings.TrimPrefix(e, "."), ".")
	for _, l := range labels {
		if l == "" || strings.ContainsFunc(l, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_'
		}) {
			return errors.New(`want an IP address, a prefix, or a host name or suffix of lower-case letters, digits, "-" and "_" in dot-separated labels`)
		}
	}

	last := labels[len(labels)-1]
	if strings.HasPrefix(last, "0x") || strings.Trim(last, "0123456789") == "" {
		return errors.New("looks like an IPv4 address in a non-standard form; write it in dotted-decimal form, such as 127.0.0.1")
	}

	return nil
}

func (p Policy) AllowsHost(host string, port uint16) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}

	return slices.ContainsFunc(p.Allow, func(s string) bool {
		e, err := parseEntry(s)
		if err != nil || e.name == "" || !e.allowsPort(port) {
			return false
		}

		if strings.HasPrefix(e.name, ".") {
			return len(host) > len(e.name) && strings.HasSuffix(host, e.name)
		}

		return host == e.name
	})
}

// Control is a [net.Dialer.ControlContext]: it checks the address after name
// resolution.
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

	orig := ap.Addr().WithZone("")

	addr := unwrap(orig)
	if p.allowsAddr(orig, addr, ap.Port()) {
		return true
	}

	if matches(private, addr) {
		return p.AllowPrivate
	}

	return !matches(forbidden, addr)
}

func (p Policy) allowsAddr(orig, addr netip.Addr, port uint16) bool {
	return slices.ContainsFunc(p.Allow, func(s string) bool {
		e, err := parseEntry(s)

		return err == nil && e.name == "" && e.allowsPort(port) && (e.pfx.Contains(orig) || e.pfx.Contains(addr))
	})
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
