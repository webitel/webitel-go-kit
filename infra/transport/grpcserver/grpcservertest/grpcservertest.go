// Package grpcservertest serves a grpcserver.Server on an in-memory listener,
// so a test calls a service through the real interceptor chain.
package grpcservertest

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver/internal/listener"
)

const stopTimeout = 5 * time.Second

// New serves on an in-memory listener with the defaults of grpcserver
// (WithoutAuth unless opts say otherwise) and returns a connection to it.
// register adds the services. Both are closed by the test cleanup.
func New(tb testing.TB, register func(grpc.ServiceRegistrar), opts ...grpcserver.Option) *grpc.ClientConn {
	tb.Helper()

	lis := bufconn.Listen(1 << 20)

	s, err := grpcserver.New(grpcserver.Config{Addr: "bufnet"},
		append([]grpcserver.Option{grpcserver.WithoutAuth()}, opts...)...)
	if err != nil {
		tb.Fatalf("grpcservertest: new server: %v", err)
	}

	register(s)

	if err := s.Start(listener.NewContext(tb.Context(), lis)); err != nil {
		tb.Fatalf("grpcservertest: start server: %v", err)
	}

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		_ = s.Stop(context.Background())

		tb.Fatalf("grpcservertest: dial: %v", err)
	}

	tb.Cleanup(func() {
		if err := conn.Close(); err != nil {
			tb.Errorf("grpcservertest: close connection: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
		defer cancel()

		if err := s.Stop(ctx); err != nil {
			tb.Errorf("grpcservertest: stop server: %v", err)
		}
	})

	return conn
}
