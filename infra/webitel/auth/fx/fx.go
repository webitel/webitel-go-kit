// Package authfx wires infra/webitel/auth into an fx application: auth.Dial opens the
// gRPC connection to go.webitel.app through service discovery, and the client
// closes it on stop. It provides *auth.Client and, given a WebitelAPI, *auth.Authorizer
// and grpcserver.AuthFunc, which transportfx.Server picks up.
//
//	fx.New(
//		discoveryfx.Module(discoveryfx.Config{ /* ... */ }),
//		authfx.Module(authfx.Config{}, auditpb.WebitelAPI),
//		transportfx.Server(grpcserver.Config{ /* ... */ }),
//	)
//
// The graph must contain a discovery.DiscoveryProvider, for example from
// discoveryfx.Module.
package authfx

import (
	"context"
	"time"

	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
	"github.com/webitel/webitel-go-kit/infra/webitel/auth"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Config for Module. Zero fields take the defaults of infra/webitel/auth.
type Config struct {
	// Service is the discovery name of the auth service; defaults to auth.DefaultService.
	Service string
	// A zero TLS connects without TLS.
	TLS grpcclient.TLS
	// CacheTTL is how long a session is reused; zero takes the default.
	CacheTTL time.Duration
	// DisableCache turns the session cache off.
	DisableCache bool
	// CacheSize bounds the number of cached sessions.
	CacheSize int
	// CallTimeout bounds one UserInfo call.
	CallTimeout time.Duration
}

func (c Config) options() []auth.DialOption {
	var opts []auth.DialOption
	switch {
	case c.DisableCache:
		opts = append(opts, auth.WithCacheTTL(0))
	case c.CacheTTL > 0:
		opts = append(opts, auth.WithCacheTTL(c.CacheTTL))
	}

	// Non-positive values keep the defaults in infra/webitel/auth.
	return append(opts, auth.WithCacheSize(c.CacheSize), auth.WithCallTimeout(c.CallTimeout))
}

type params struct {
	fx.In

	Lifecycle fx.Lifecycle
	Discovery discovery.DiscoveryProvider
	Logger    *logging.Logger `optional:"true"`
}

// Module provides *auth.Client and, when webitelAPI (the WebitelAPI variable of
// protoc-gen-go-webitel) is not nil, *auth.Authorizer and grpcserver.AuthFunc.
func Module(cfg Config, webitelAPI any) fx.Option {
	opts := []fx.Option{
		fx.Provide(func(p params) (*auth.Client, error) { return provide(cfg, p) }),
		fx.Invoke(func(*auth.Client) {}),
	}
	if webitelAPI != nil {
		opts = append(opts,
			fx.Provide(
				func(c *auth.Client) (*auth.Authorizer, error) { return newAuthorizer(c, webitelAPI) },
				func(a *auth.Authorizer) grpcserver.AuthFunc { return a.Authorize },
			),
			fx.Invoke(func(*auth.Authorizer) {}),
		)
	}

	return fx.Module("auth", opts...)
}

func provide(cfg Config, p params) (*auth.Client, error) {
	opts := append(cfg.options(),
		auth.WithService(cfg.Service),
		auth.WithLogger(p.Logger),
	)

	client, err := auth.Dial(p.Discovery, grpcclient.Config{TLS: cfg.TLS}, opts...)
	if err != nil {
		return nil, err
	}

	// Close also closes the connection.
	p.Lifecycle.Append(fx.Hook{
		OnStop: func(context.Context) error { return client.Close() },
	})

	return client, nil
}

// newAuthorizer closes the client on error: a failed start never runs the stop hook.
func newAuthorizer(c *auth.Client, webitelAPI any) (*auth.Authorizer, error) {
	a, err := auth.NewAuthorizer(c, webitelAPI)
	if err != nil {
		_ = c.Close()

		return nil, err
	}

	return a, nil
}
