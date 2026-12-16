package egress

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
)

// Dialer dials host names after checking every address they resolve to against Policy.
type Dialer struct {
	Policy Policy

	Dialer net.Dialer

	Resolver *net.Resolver
}

func (d *Dialer) Resolve(ctx context.Context, host string, port uint16) ([]netip.Addr, error) {
	if len(d.Policy.Ports) > 0 && !slices.Contains(d.Policy.Ports, port) {
		return nil, fmt.Errorf("%w: port %d", ErrDenied, port)
	}

	if addr, err := netip.ParseAddr(host); err == nil {
		if !d.Policy.permits(netip.AddrPortFrom(addr, port).String()) {
			return nil, fmt.Errorf("%w: %s", ErrDenied, addr)
		}

		return []netip.Addr{addr}, nil
	}

	r := d.Resolver
	if r == nil {
		r = net.DefaultResolver
	}

	addrs, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("egress: resolve %s: %w", host, err)
	}

	if len(addrs) == 0 {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}

	if d.Policy.AllowsHost(host) {
		return addrs, nil
	}

	for _, a := range addrs {
		if !d.Policy.permits(netip.AddrPortFrom(a, port).String()) {
			return nil, fmt.Errorf("%w: %s resolves to %s", ErrDenied, host, a)
		}
	}

	return addrs, nil
}

func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}

	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("egress: invalid port %q in %q", portStr, address)
	}

	addrs, err := d.Resolve(ctx, host, uint16(port))
	if err != nil {
		return nil, err
	}

	dialer := d.Dialer

	if !d.Policy.AllowsHost(host) {
		dialer.ControlContext = d.Policy.Control
	}

	var lastErr error

	for _, a := range addrs {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(a.String(), portStr))
		if err == nil {
			return conn, nil
		}

		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}

	return nil, lastErr
}
