package egress

import (
	"context"
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPolicyControl(t *testing.T) {
	private := Policy{AllowPrivate: true}
	loopback := Policy{Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}

	tests := []struct {
		name    string
		address string
		policy  Policy
		allowed bool
	}{
		{"public v4", "8.8.8.8:443", Policy{}, true},
		{"loopback", "127.0.0.1:80", Policy{}, false},
		{"loopback allowed", "127.0.0.1:80", loopback, true},
		{"loopback v6", "[::1]:80", Policy{}, false},
		{"unspecified", "0.0.0.0:80", Policy{}, false},
		{"this network", "0.1.2.3:80", Policy{}, false},
		{"link-local metadata", "169.254.169.254:80", Policy{}, false},
		{"link-local v6", "[fe80::1]:80", Policy{}, false},
		{"multicast", "224.0.0.1:80", Policy{}, false},
		{"broadcast", "255.255.255.255:80", Policy{}, false},
		{"multicast v6", "[ff02::1]:80", Policy{}, false},
		{"test-net-1", "192.0.2.10:80", Policy{}, false},
		{"benchmarking", "198.18.0.1:80", Policy{}, false},
		{"test-net-2", "198.51.100.1:80", Policy{}, false},
		{"test-net-3", "203.0.113.1:80", Policy{}, false},
		{"documentation v6", "[2001:db8::1]:80", Policy{}, false},
		{"6to4", "[2002:7f00:1::]:80", Policy{}, false},
		{"10/8", "10.0.0.5:80", Policy{}, false},
		{"10/8 allowed", "10.0.0.5:80", private, true},
		{"172.16/12", "172.16.0.1:80", Policy{}, false},
		{"172.16/12 allowed", "172.16.0.1:80", private, true},
		{"192.168/16", "192.168.1.1:80", Policy{}, false},
		{"192.168/16 allowed", "192.168.1.1:80", private, true},
		{"cgnat", "100.64.0.1:80", Policy{}, false},
		{"cgnat allowed", "100.64.0.1:80", private, true},
		{"ula", "[fd00::1]:80", Policy{}, false},
		{"ula allowed", "[fd00::1]:80", private, true},
		{"zoned link-local", "[fe80::1%eth0]:80", Policy{}, false},
		{"zoned ula", "[fd00::1%eth0]:80", Policy{}, false},
		{"zoned ula allowed", "[fd00::1%eth0]:80", private, true},
		{"mapped private", "[::ffff:10.0.0.5]:80", Policy{}, false},
		{"mapped private allowed", "[::ffff:10.0.0.5]:80", private, true},
		{"mapped loopback", "[::ffff:127.0.0.1]:80", Policy{}, false},
		{"mapped loopback allowed", "[::ffff:127.0.0.1]:80", loopback, true},
		{"mapped public", "[::ffff:8.8.8.8]:443", Policy{}, true},
		{"nat64 loopback", "[64:ff9b::7f00:1]:80", Policy{}, false},
		{"nat64 public", "[64:ff9b::808:808]:443", Policy{}, true},
		{"nat64 local-use", "[64:ff9b:1::808:808]:443", Policy{}, false},
		{"port allowed", "8.8.8.8:443", Policy{Ports: []uint16{443}}, true},
		{"port denied", "8.8.8.8:80", Policy{Ports: []uint16{443}}, false},
		{
			"port applies to allow",
			"10.0.0.5:80",
			Policy{Allow: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, Ports: []uint16{443}},
			false,
		},
		{"not an ip", "not-an-ip:80", Policy{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.policy.Control(context.Background(), "tcp", tt.address, nil)
			if tt.allowed {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrDenied)
			assert.ErrorContains(t, err, tt.address)
		})
	}
}

func TestPolicyDialer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })

	d := &net.Dialer{ControlContext: Policy{}.Control}
	conn, err := d.Dial("tcp", l.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}
	require.ErrorIs(t, err, ErrDenied)
}
