package transportfx_test

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.uber.org/fx"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"

	discoveryfx "github.com/webitel/webitel-go-kit/infra/discovery/fx"
	healthfx "github.com/webitel/webitel-go-kit/infra/health/fx"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"

	transportfx "github.com/webitel/webitel-go-kit/infra/transport/fx"
)

type handler struct {
	testgrpc.UnimplementedTestServiceServer

	storage testgrpc.TestServiceClient
}

func authenticate(ctx context.Context) (context.Context, error) {
	return ctx, nil
}

func ExampleServer() {
	app := fx.New(
		fx.StopTimeout(30*time.Second),
		fx.Supply(slog.Default()),
		healthfx.Module(healthfx.Config{HTTPAddr: ":8081"}),
		discoveryfx.Module(discoveryfx.Config{Addr: "127.0.0.1:8500", Name: "cases"}),
		// In a Webitel service authfx.Module provides the AuthFunc.
		fx.Provide(func() grpcserver.AuthFunc { return authenticate }),
		transportfx.Server(grpcserver.Config{Addr: ":8080"}),
		transportfx.Conn("discovery:///storage", grpcclient.Config{}),
		transportfx.Client("discovery:///storage", testgrpc.NewTestServiceClient),
		fx.Invoke(func(s *grpcserver.Server, storage testgrpc.TestServiceClient) {
			testgrpc.RegisterTestServiceServer(s, handler{storage: storage})
		}),
	)
	if err := app.Err(); err != nil {
		fmt.Println(err)
	}
}
