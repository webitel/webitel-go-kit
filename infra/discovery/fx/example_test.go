package discoveryfx_test

import (
	"fmt"
	"log/slog"

	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	healthfx "github.com/webitel/webitel-go-kit/infra/health/fx"

	discoveryfx "github.com/webitel/webitel-go-kit/infra/discovery/fx"
)

func ExampleModule() {
	app := fx.New(
		fx.Supply(slog.Default()),
		healthfx.Module(healthfx.Config{HTTPAddr: ":8081"}),
		discoveryfx.Module(discoveryfx.Config{
			Addr:    "127.0.0.1:8500",
			Name:    "im-contacts",
			Version: "26.02.0",
		}),
		// transportfx.Server adds the gRPC server URL to this group itself.
		fx.Provide(fx.Annotate(
			func() discovery.Endpoint {
				return func() (string, error) { return "grpc://10.0.0.7:9000", nil }
			},
			fx.ResultTags(`group:"discovery.endpoints"`),
		)),
		healthfx.Shutdown(),
	)
	if err := app.Err(); err != nil {
		fmt.Println(err)
	}
}
