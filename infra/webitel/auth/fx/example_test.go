package authfx_test

import (
	"fmt"

	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	transportfx "github.com/webitel/webitel-go-kit/infra/transport/fx"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
	"github.com/webitel/webitel-go-kit/infra/webitel/auth"

	authfx "github.com/webitel/webitel-go-kit/infra/webitel/auth/fx"
)

func ExampleModule() {
	var (
		d          discovery.DiscoveryProvider // for example, from discoveryfx.Module
		webitelAPI any                         // the WebitelAPI variable of protoc-gen-go-webitel
	)

	app := fx.New(
		fx.Provide(func() discovery.DiscoveryProvider { return d }),
		authfx.Module(authfx.Config{}, webitelAPI),
		transportfx.Server(grpcserver.Config{Addr: ":8080"}),
	)
	if err := app.Err(); err != nil {
		fmt.Println(err)
	}
}

// A service without a WebitelAPI passes nil and provides the AuthFunc itself.
func ExampleModule_withoutWebitelAPI() {
	var d discovery.DiscoveryProvider // for example, from discoveryfx.Module

	app := fx.New(
		fx.Provide(func() discovery.DiscoveryProvider { return d }),
		authfx.Module(authfx.Config{}, nil),
		fx.Provide(func(c *auth.Client) grpcserver.AuthFunc { return c.Authenticate }),
		transportfx.Server(grpcserver.Config{Addr: ":8080"}),
	)
	if err := app.Err(); err != nil {
		fmt.Println(err)
	}
}
