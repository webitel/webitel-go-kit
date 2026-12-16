package grpcserver_test

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"time"

	testgrpc "google.golang.org/grpc/interop/grpc_testing"

	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
)

type handler struct {
	testgrpc.UnimplementedTestServiceServer
}

// The context authenticate returns goes to the handler.
func authenticate(ctx context.Context) (context.Context, error) {
	return ctx, nil
}

func ExampleNew() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	srv, err := grpcserver.New(grpcserver.Config{Addr: ":8080"},
		grpcserver.WithAuth(authenticate),
		grpcserver.WithPublicMethods("/grpc.testing.TestService/EmptyCall"),
	)
	if err != nil {
		fmt.Println(err)

		return
	}

	testgrpc.RegisterTestServiceServer(srv, handler{})

	if err := srv.Start(ctx); err != nil {
		fmt.Println(err)

		return
	}

	endpoint, err := srv.Endpoint() // "grpc://10.0.0.5:8080", register it in discovery
	fmt.Println(endpoint, err)

	select {
	case <-ctx.Done():
	case <-srv.Done(): // srv.Err() tells why
	}

	stopCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
	defer stop()

	if err := srv.Stop(stopCtx); err != nil {
		fmt.Println(err)
	}
}
