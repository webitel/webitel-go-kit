package egress

import (
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/dnstest"
)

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
			name:   "allowed host on its port",
			policy: Policy{Allow: []string{".corp.example:443"}},
			host:   "crm.corp.example",
			port:   443,
			want:   []netip.Addr{netip.MustParseAddr("10.0.0.5")},
		},
		{
			name:    "allowed host on another port",
			policy:  Policy{Allow: []string{".corp.example:443"}},
			host:    "crm.corp.example",
			port:    80,
			denied:  true,
			errText: "10.0.0.5",
		},
		{
			name:    "address entry on another port",
			policy:  Policy{Allow: []string{"10.0.0.5:443"}},
			host:    "crm.corp.example",
			port:    80,
			denied:  true,
			errText: "10.0.0.5",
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
			r := dnstest.New(t, zone).Resolver()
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

func TestDialerLiteral(t *testing.T) {
	srv := dnstest.New(t, nil)
	r := srv.Resolver()
	d := &Dialer{Resolver: r}

	for _, address := range []string{"[::1]:80", "[::ffff:127.0.0.1]:80", "169.254.169.254:80"} {
		t.Run(address, func(t *testing.T) {
			_, err := d.DialContext(t.Context(), "tcp", address)
			require.ErrorIs(t, err, ErrDenied)
		})
	}

	assert.Zero(t, srv.Queries())
}

func TestDialerResolveErrors(t *testing.T) {
	r := dnstest.New(t, map[string][]string{"empty.test": {}}).Resolver()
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

	r := dnstest.New(t, map[string][]string{"local.test": {"127.0.0.1"}}).Resolver()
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
