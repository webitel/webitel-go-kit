package egress

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	dnsTypeA    = 1
	dnsTypeAAAA = 28
	dnsNXDomain = 3
)

// fakeDNS answers A and AAAA queries from a table. A name missing from the
// table gets NXDOMAIN; a name with an empty list gets an empty answer.
type fakeDNS struct {
	queries atomic.Int64
}

func newResolver(t *testing.T, zone map[string][]string) (*net.Resolver, *fakeDNS) {
	t.Helper()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &fakeDNS{}
	done := make(chan struct{})

	go func() {
		defer close(done)

		buf := make([]byte, 512)

		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}

			srv.queries.Add(1)

			if resp := answer(buf[:n], zone); resp != nil {
				_, _ = pc.WriteTo(resp, from)
			}
		}
	}()

	t.Cleanup(func() {
		_ = pc.Close()
		<-done
	})

	r := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer

			return d.DialContext(ctx, "udp", pc.LocalAddr().String())
		},
	}

	return r, srv
}

func answer(q []byte, zone map[string][]string) []byte {
	if len(q) < 12 {
		return nil
	}

	i := 12

	var labels []string

	for i < len(q) && q[i] != 0 {
		l := int(q[i])
		if i+1+l > len(q) {
			return nil
		}

		labels = append(labels, string(q[i+1:i+1+l]))
		i += 1 + l
	}

	end := i + 1 + 4
	if end > len(q) {
		return nil
	}

	qtype := binary.BigEndian.Uint16(q[i+1:])
	name := strings.ToLower(strings.Join(labels, "."))
	addrs, ok := zone[name]

	resp := make([]byte, 0, 512)
	resp = append(resp, q[0], q[1])

	flags := uint16(0x8180)
	if !ok {
		flags |= dnsNXDomain
	}

	var rdata [][]byte

	for _, s := range addrs {
		a := netip.MustParseAddr(s)
		switch {
		case a.Is4() && qtype == dnsTypeA:
			b := a.As4()
			rdata = append(rdata, b[:])
		case a.Is6() && qtype == dnsTypeAAAA:
			b := a.As16()
			rdata = append(rdata, b[:])
		}
	}

	resp = binary.BigEndian.AppendUint16(resp, flags)
	resp = binary.BigEndian.AppendUint16(resp, 1)
	resp = binary.BigEndian.AppendUint16(resp, uint16(len(rdata)))
	resp = append(resp, 0, 0, 0, 0)
	resp = append(resp, q[12:end]...)

	for _, r := range rdata {
		resp = append(resp, 0xC0, 0x0C)
		resp = binary.BigEndian.AppendUint16(resp, qtype)
		resp = binary.BigEndian.AppendUint16(resp, 1)
		resp = binary.BigEndian.AppendUint32(resp, 60)
		resp = binary.BigEndian.AppendUint16(resp, uint16(len(r)))
		resp = append(resp, r...)
	}

	return resp
}

func TestDialerResolve(t *testing.T) {
	zone := map[string][]string{
		"public.test":      {"8.8.8.8"},
		"mixed.test":       {"8.8.8.8", "10.0.0.1"},
		"crm.corp.example": {"10.0.0.5"},
		"two.corp.example": {"10.0.0.5", "10.0.0.6"},
	}

	tests := []struct {
		name    string
		policy  Policy
		host    string
		port    uint16
		want    []netip.Addr
		denied  bool
		errText string
	}{
		{
			name: "public",
			host: "public.test",
			port: 80,
			want: []netip.Addr{netip.MustParseAddr("8.8.8.8")},
		},
		{
			name:    "one forbidden address denies all",
			host:    "mixed.test",
			port:    80,
			denied:  true,
			errText: "10.0.0.1",
		},
		{
			name:   "allowed host skips ranges",
			policy: Policy{Allow: []string{".corp.example"}},
			host:   "crm.corp.example",
			port:   80,
			want:   []netip.Addr{netip.MustParseAddr("10.0.0.5")},
		},
		{
			name:   "ports apply to allowed host",
			policy: Policy{Allow: []string{".corp.example"}, Ports: []uint16{443}},
			host:   "crm.corp.example",
			port:   80,
			denied: true,
		},
		{
			name:   "address entry permits a name resolving to it",
			policy: Policy{Allow: []string{"10.0.0.5"}},
			host:   "crm.corp.example",
			port:   80,
			want:   []netip.Addr{netip.MustParseAddr("10.0.0.5")},
		},
		{
			name:    "address entry does not trust the name",
			policy:  Policy{Allow: []string{"10.0.0.5"}},
			host:    "two.corp.example",
			port:    80,
			denied:  true,
			errText: "10.0.0.6",
		},
		{
			name:   "mixed list",
			policy: Policy{Allow: []string{"10.0.0.5", "two.corp.example"}},
			host:   "two.corp.example",
			port:   80,
			want:   []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("10.0.0.6")},
		},
		{
			name:   "name entry does not permit a literal",
			policy: Policy{Allow: []string{"crm.corp.example"}},
			host:   "10.0.0.5",
			port:   80,
			denied: true,
		},
		{
			name:   "private host not allowed",
			host:   "crm.corp.example",
			port:   80,
			denied: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := newResolver(t, zone)
			d := &Dialer{Policy: tt.policy, Resolver: r}

			got, err := d.Resolve(t.Context(), tt.host, tt.port)
			if tt.denied {
				require.ErrorIs(t, err, ErrDenied)

				if tt.errText != "" {
					assert.ErrorContains(t, err, tt.errText)
				}

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDialerPortBeforeDNS(t *testing.T) {
	r, srv := newResolver(t, map[string][]string{"public.test": {"8.8.8.8"}})
	d := &Dialer{Policy: Policy{Ports: []uint16{443}}, Resolver: r}

	_, err := d.Resolve(t.Context(), "public.test", 80)
	require.ErrorIs(t, err, ErrDenied)
	assert.Zero(t, srv.queries.Load())
}

func TestDialerLiteral(t *testing.T) {
	r, srv := newResolver(t, nil)
	d := &Dialer{Resolver: r}

	for _, address := range []string{"[::1]:80", "[::ffff:127.0.0.1]:80", "169.254.169.254:80"} {
		t.Run(address, func(t *testing.T) {
			_, err := d.DialContext(t.Context(), "tcp", address)
			require.ErrorIs(t, err, ErrDenied)
		})
	}

	assert.Zero(t, srv.queries.Load())
}

func TestDialerResolveErrors(t *testing.T) {
	r, _ := newResolver(t, map[string][]string{"empty.test": {}})
	d := &Dialer{Resolver: r}

	for _, host := range []string{"missing.test", "empty.test"} {
		t.Run(host, func(t *testing.T) {
			_, err := d.Resolve(t.Context(), host, 80)
			require.Error(t, err)
			assert.ErrorAs(t, err, new(*net.DNSError))
			assert.False(t, errors.Is(err, ErrDenied))
		})
	}
}

func TestDialerDialContext(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	t.Cleanup(func() { _ = ln.Close() })

	var accepted atomic.Int64

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}

			accepted.Add(1)
			_ = c.Close()
		}
	}()

	r, _ := newResolver(t, map[string][]string{"local.test": {"127.0.0.1"}})
	addr := ln.Addr().String()
	_, port, _ := net.SplitHostPort(addr)

	t.Run("empty policy", func(t *testing.T) {
		d := &Dialer{Resolver: r}

		_, err := d.DialContext(t.Context(), "tcp", addr)
		require.ErrorIs(t, err, ErrDenied)

		time.Sleep(50 * time.Millisecond)
		assert.Zero(t, accepted.Load())
	})

	t.Run("allowed prefix", func(t *testing.T) {
		d := &Dialer{Policy: Policy{Allow: []string{"127.0.0.1/32"}}, Resolver: r}

		c, err := d.DialContext(t.Context(), "tcp", addr)
		require.NoError(t, err)
		require.NoError(t, c.Close())
	})

	t.Run("allowed host", func(t *testing.T) {
		d := &Dialer{Policy: Policy{Allow: []string{"local.test"}}, Resolver: r}

		c, err := d.DialContext(t.Context(), "tcp", net.JoinHostPort("local.test", port))
		require.NoError(t, err)
		require.NoError(t, c.Close())
	})

	t.Run("host not allowed", func(t *testing.T) {
		d := &Dialer{Resolver: r}

		_, err := d.DialContext(t.Context(), "tcp", net.JoinHostPort("local.test", port))
		require.ErrorIs(t, err, ErrDenied)
	})
}
