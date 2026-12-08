package grpcclient

import (
	"context"
	"crypto/tls"
	"net"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

func TestForwardedHeaders(t *testing.T) {
	tests := []struct {
		name     string
		names    []string
		in       metadata.MD
		out      metadata.MD
		wantAcc  []string
		wantNone string
	}{
		{
			name:     "copied",
			in:       metadata.Pairs("x-webitel-access", "tok", "x-other", "no"),
			wantAcc:  []string{"tok"},
			wantNone: "x-other",
		},
		{
			name:    "explicit outgoing value wins",
			in:      metadata.Pairs("x-webitel-access", "tok"),
			out:     metadata.Pairs("x-webitel-access", "explicit"),
			wantAcc: []string{"explicit"},
		},
		{
			name:    "duplicate names",
			names:   []string{"X-Webitel-Access", "x-webitel-access", "X-WEBITEL-ACCESS"},
			in:      metadata.Pairs("x-webitel-access", "tok"),
			wantAcc: []string{"tok"},
		},
		{
			name: "nothing incoming",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			names := tt.names
			if names == nil {
				names = []string{"X-Webitel-Access"}
			}

			var got metadata.MD

			c := dial(t, "passthrough:///"+startServer(t, &testService{
				emptyCall: func(ctx context.Context, _ int32) error {
					got, _ = metadata.FromIncomingContext(ctx)

					return nil
				},
			}), Config{}, WithForwardedHeaders(names...))

			ctx := t.Context()
			if tt.in != nil {
				ctx = metadata.NewIncomingContext(ctx, tt.in)
			}

			if tt.out != nil {
				ctx = metadata.NewOutgoingContext(ctx, tt.out)
			}

			require.NoError(t, call(ctx, c))

			assert.Equal(t, tt.wantAcc, got.Get("x-webitel-access"))

			if tt.wantNone != "" {
				assert.Empty(t, got.Get(tt.wantNone))
			}
		})
	}
}

func TestForwardedHeaders_Stream(t *testing.T) {
	var got metadata.MD

	c := dial(t, "passthrough:///"+startServer(t, &testService{
		outputCall: func(srv grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
			got, _ = metadata.FromIncomingContext(srv.Context())

			return nil
		},
	}), Config{}, WithForwardedHeaders("x-webitel-access"))

	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-webitel-access", "tok"))
	s, err := outputCall(ctx, c)
	require.NoError(t, err)

	_, _ = s.Recv()

	assert.Equal(t, []string{"tok"}, got.Get("x-webitel-access"))
}

func TestHeaders(t *testing.T) {
	var unary, stream metadata.MD

	c := dial(t, "passthrough:///"+startServer(t, &testService{
		emptyCall: func(ctx context.Context, _ int32) error {
			unary, _ = metadata.FromIncomingContext(ctx)

			return nil
		},
		outputCall: func(srv grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
			stream, _ = metadata.FromIncomingContext(srv.Context())

			return nil
		},
	}), Config{}, WithHeaders("From-Service", "flow_manager"))

	require.NoError(t, call(t.Context(), c))
	s, err := outputCall(t.Context(), c)
	require.NoError(t, err)

	_, _ = s.Recv()

	assert.Equal(t, []string{"flow_manager"}, unary.Get("from-service"))
	assert.Equal(t, []string{"flow_manager"}, stream.Get("from-service"))
}

func TestChainOrder(t *testing.T) {
	opts := []Option{
		WithForwardedHeaders("x-webitel-access"),
		WithHeaders("from-service", "flow_manager"),
	}
	in := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-webitel-access", "tok"))

	t.Run("unary", func(t *testing.T) {
		var (
			md          metadata.MD
			hasDeadline bool
		)

		o := slices.Concat(opts, []Option{WithUnaryInterceptors(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, co ...grpc.CallOption) error {
			md, _ = metadata.FromOutgoingContext(ctx)
			_, hasDeadline = ctx.Deadline()

			return invoker(ctx, method, req, reply, cc, co...)
		})})
		c := dial(t, "passthrough:///"+startServer(t, &testService{}), Config{}, o...)

		_, err := c.EmptyCall(in, &testgrpc.Empty{})
		require.NoError(t, err)
		assert.Equal(t, []string{"tok"}, md.Get("x-webitel-access"))
		assert.Equal(t, []string{"flow_manager"}, md.Get("from-service"))
		assert.True(t, hasDeadline)
	})

	t.Run("stream", func(t *testing.T) {
		var md metadata.MD

		o := slices.Concat(opts, []Option{WithStreamInterceptors(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, co ...grpc.CallOption) (grpc.ClientStream, error) {
			md, _ = metadata.FromOutgoingContext(ctx)

			return streamer(ctx, desc, cc, method, co...)
		})})
		c := dial(t, "passthrough:///"+startServer(t, &testService{}), Config{}, o...)

		s, err := outputCall(in, c)
		require.NoError(t, err)

		_, _ = s.Recv()

		assert.Equal(t, []string{"tok"}, md.Get("x-webitel-access"))
		assert.Equal(t, []string{"flow_manager"}, md.Get("from-service"))
	})
}

func TestTokenCredentials(t *testing.T) {
	tests := []struct {
		name string
		in   metadata.MD
		out  metadata.MD
		want map[string]string
	}{
		{
			name: "incoming token",
			in:   metadata.Pairs("x-webitel-access", "tok", "x-other", "no"),
			want: map[string]string{"x-webitel-access": "tok"},
		},
		{
			name: "first incoming value",
			in:   metadata.Pairs("x-webitel-access", "tok", "x-webitel-access", "second"),
			want: map[string]string{"x-webitel-access": "tok"},
		},
		{
			name: "outgoing token wins",
			in:   metadata.Pairs("x-webitel-access", "tok"),
			out:  metadata.Pairs("x-webitel-access", "explicit"),
		},
		{
			name: "other outgoing key",
			in:   metadata.Pairs("x-webitel-access", "tok"),
			out:  metadata.Pairs("x-other", "no"),
			want: map[string]string{"x-webitel-access": "tok"},
		},
		{
			name: "no incoming token",
			in:   metadata.Pairs("x-other", "no"),
		},
		{
			name: "no metadata",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			if tt.in != nil {
				ctx = metadata.NewIncomingContext(ctx, tt.in)
			}

			if tt.out != nil {
				ctx = metadata.NewOutgoingContext(ctx, tt.out)
			}

			c := tokenCredentials{key: "x-webitel-access"}

			got, err := c.GetRequestMetadata(ctx)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.True(t, c.RequireTransportSecurity())
		})
	}
}

// startTLSServer serves svc over TLS and returns its host:port and a client
// config that trusts it.
func startTLSServer(t *testing.T, svc testgrpc.TestServiceServer) (string, Config) {
	t.Helper()

	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "storage")

	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	require.NoError(t, err)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	s := grpc.NewServer(grpc.Creds(credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})))
	testgrpc.RegisterTestServiceServer(s, svc)

	go func() { _ = s.Serve(lis) }()

	t.Cleanup(s.Stop)

	return lis.Addr().String(), Config{TLS: TLS{Enabled: true, CA: caFile, ServerName: "storage"}}
}

func TestForwardedToken(t *testing.T) {
	tests := []struct {
		name string
		in   metadata.MD
		out  metadata.MD
		want []string
	}{
		{
			name: "incoming token sent once",
			in:   metadata.Pairs("x-webitel-access", "tok"),
			want: []string{"tok"},
		},
		{
			name: "outgoing token only",
			in:   metadata.Pairs("x-webitel-access", "tok"),
			out:  metadata.Pairs("x-webitel-access", "explicit"),
			want: []string{"explicit"},
		},
		{
			name: "no incoming token",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var unary, stream metadata.MD

			addr, cfg := startTLSServer(t, &testService{
				emptyCall: func(ctx context.Context, _ int32) error {
					unary, _ = metadata.FromIncomingContext(ctx)

					return nil
				},
				outputCall: func(srv grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
					stream, _ = metadata.FromIncomingContext(srv.Context())

					return nil
				},
			})
			c := dial(t, "passthrough:///"+addr, cfg, WithForwardedToken("X-Webitel-Access"))

			ctx := t.Context()
			if tt.in != nil {
				ctx = metadata.NewIncomingContext(ctx, tt.in)
			}

			if tt.out != nil {
				ctx = metadata.NewOutgoingContext(ctx, tt.out)
			}

			require.NoError(t, call(ctx, c))

			s, err := outputCall(ctx, c)
			require.NoError(t, err)

			_, _ = s.Recv()

			assert.Equal(t, tt.want, unary.Get("x-webitel-access"))
			assert.Equal(t, tt.want, stream.Get("x-webitel-access"))
		})
	}
}
