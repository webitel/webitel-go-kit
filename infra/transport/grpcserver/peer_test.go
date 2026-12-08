package grpcserver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

// contextStream is a server stream that only has a context.
type contextStream struct {
	grpc.ServerStream

	ctx context.Context
}

func (s *contextStream) Context() context.Context { return s.ctx }

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fd00::/8")}
	peerAt := func(ip string) *peer.Peer {
		return &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(ip), Port: 41000}}
	}

	tests := []struct {
		name   string
		peer   *peer.Peer
		md     metadata.MD
		want   netip.Addr
		wantOK bool
	}{
		{
			name:   "untrusted peer with X-Forwarded-For",
			peer:   peerAt("203.0.113.9"),
			md:     metadata.Pairs("x-forwarded-for", "1.2.3.4"),
			want:   netip.MustParseAddr("203.0.113.9"),
			wantOK: true,
		},
		{
			name:   "untrusted peer with X-Real-IP",
			peer:   peerAt("203.0.113.9"),
			md:     metadata.Pairs("x-real-ip", "1.2.3.4"),
			want:   netip.MustParseAddr("203.0.113.9"),
			wantOK: true,
		},
		{
			name:   "trusted peer with X-Forwarded-For",
			peer:   peerAt("10.0.0.2"),
			md:     metadata.Pairs("x-forwarded-for", "198.51.100.7, 10.0.0.3"),
			want:   netip.MustParseAddr("198.51.100.7"),
			wantOK: true,
		},
		{
			name:   "trusted peer with X-Real-IP",
			peer:   peerAt("10.0.0.2"),
			md:     metadata.Pairs("x-real-ip", "198.51.100.8"),
			want:   netip.MustParseAddr("198.51.100.8"),
			wantOK: true,
		},
		{
			name:   "trusted peer with repeated X-Forwarded-For",
			peer:   peerAt("10.0.0.2"),
			md:     metadata.MD{"x-forwarded-for": {"1.2.3.4", "198.51.100.7, 10.0.0.3"}},
			want:   netip.MustParseAddr("198.51.100.7"),
			wantOK: true,
		},
		{
			name:   "trusted peer with repeated X-Real-IP",
			peer:   peerAt("10.0.0.2"),
			md:     metadata.MD{"x-real-ip": {"1.2.3.4", "198.51.100.8"}},
			want:   netip.MustParseAddr("198.51.100.8"),
			wantOK: true,
		},
		{
			name:   "trusted peer without headers",
			peer:   peerAt("10.0.0.2"),
			want:   netip.MustParseAddr("10.0.0.2"),
			wantOK: true,
		},
		{
			name:   "untrusted IPv6 peer with X-Forwarded-For",
			peer:   peerAt("2001:db8::9"),
			md:     metadata.Pairs("x-forwarded-for", "2001:db8::1"),
			want:   netip.MustParseAddr("2001:db8::9"),
			wantOK: true,
		},
		{
			name:   "trusted IPv6 peer with X-Forwarded-For",
			peer:   peerAt("fd00::2"),
			md:     metadata.Pairs("x-forwarded-for", "2001:db8::7, fd00::3"),
			want:   netip.MustParseAddr("2001:db8::7"),
			wantOK: true,
		},
		{
			name:   "trusted peer with IPv6 X-Forwarded-For",
			peer:   peerAt("10.0.0.2"),
			md:     metadata.Pairs("x-forwarded-for", "2001:db8::7"),
			want:   netip.MustParseAddr("2001:db8::7"),
			wantOK: true,
		},
		{
			name: "no peer",
			md:   metadata.Pairs("x-forwarded-for", "1.2.3.4"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			if tt.peer != nil {
				ctx = peer.NewContext(ctx, tt.peer)
			}

			if tt.md != nil {
				ctx = metadata.NewIncomingContext(ctx, tt.md)
			}

			var (
				got netip.Addr
				ok  bool
				md  metadata.MD
			)

			_, err := unaryRealIP(trusted)(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/pkg.S/M"},
				func(ctx context.Context, _ any) (any, error) {
					got, ok = ClientIP(ctx)
					md, _ = metadata.FromIncomingContext(ctx)

					return nil, nil
				})
			require.NoError(t, err)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.md, md, "the handler gets the metadata of the call")

			got, ok, md = netip.Addr{}, false, nil
			err = streamRealIP(trusted)(nil, &contextStream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: "/pkg.S/M"},
				func(_ any, ss grpc.ServerStream) error {
					got, ok = ClientIP(ss.Context())
					md, _ = metadata.FromIncomingContext(ss.Context())

					return nil
				})
			require.NoError(t, err)
			assert.Equal(t, tt.wantOK, ok, "stream")
			assert.Equal(t, tt.want, got, "stream")
			assert.Equal(t, tt.md, md, "the stream handler gets the metadata of the call")
		})
	}
}

func TestVerifiedPeer(t *testing.T) {
	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "svc")
	_, clientCertFile, clientKeyFile := ca.Write(t, t.TempDir(), "im-gateway")
	clientCert, err := tls.LoadX509KeyPair(clientCertFile, clientKeyFile)
	require.NoError(t, err)

	tlsCfg := Config{
		TLS: TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile, ClientAuth: ClientCertVerifyIfGiven},
	}

	tests := []struct {
		name      string
		cfg       Config
		creds     credentials.TransportCredentials
		wantNames []string
	}{
		{
			name:      "client certificate",
			cfg:       tlsCfg,
			creds:     credentials.NewTLS(&tls.Config{RootCAs: ca.Pool(), Certificates: []tls.Certificate{clientCert}, ServerName: "svc"}),
			wantNames: []string{"im-gateway"},
		},
		{
			name:  "no client certificate",
			cfg:   tlsCfg,
			creds: credentials.NewTLS(&tls.Config{RootCAs: ca.Pool(), ServerName: "svc"}),
		},
		{
			name:  "server without TLS",
			creds: insecure.NewCredentials(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				cert *x509.Certificate
				ok   bool
			)

			svc := &testService{
				unaryCall: func(ctx context.Context, _ *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
					cert, ok = VerifiedPeer(ctx)

					return &testgrpc.SimpleResponse{}, nil
				},
			}
			s, _ := startServer(t, svc, tt.cfg)
			conn := dial(t, s, tt.creds)

			require.NoError(t, unaryCall(t.Context(), testgrpc.NewTestServiceClient(conn)))

			if tt.wantNames == nil {
				assert.False(t, ok)
				assert.Nil(t, cert)

				return
			}

			require.True(t, ok)
			assert.Equal(t, tt.wantNames, cert.DNSNames)
		})
	}
}
