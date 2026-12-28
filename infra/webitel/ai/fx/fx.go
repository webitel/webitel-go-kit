// Package aifx wires infra/webitel/ai into an fx application: ai.Dial opens the
// gRPC connection to AI Hub through service discovery, and the client closes it
// on stop.
//
//	fx.New(
//		discoveryfx.Module(discoveryfx.Config{ /* ... */ }),
//		aifx.Module(aifx.Config{}),
//	)
//
// The graph must contain a discovery.DiscoveryProvider, for example from
// discoveryfx.Module.
package aifx

import (
	"time"

	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/infra/webitel/ai"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Config for Module. Zero fields take the defaults of infra/webitel/ai.
type Config struct {
	// Service is the discovery name of AI Hub; defaults to ai.DefaultService.
	Service string
	// A zero TLS connects without TLS.
	TLS grpcclient.TLS
	// Timeout bounds a unary call without a deadline; defaults to ai.DefaultTimeout.
	Timeout time.Duration
}

type params struct {
	fx.In

	Lifecycle fx.Lifecycle
	Discovery discovery.DiscoveryProvider
	Logger    *logging.Logger `optional:"true"`
}

// Module provides *ai.Client. opts are options of the connection, for example
// grpcclient.WithForwardedToken.
func Module(cfg Config, opts ...grpcclient.Option) fx.Option {
	return fx.Module("ai", fx.Provide(func(p params) (*ai.Client, error) {
		client, err := ai.Dial(p.Discovery, grpcclient.Config{TLS: cfg.TLS, Timeout: cfg.Timeout},
			ai.WithService(cfg.Service), ai.WithLogger(p.Logger), ai.WithClientOptions(opts...))
		if err != nil {
			return nil, err
		}

		p.Lifecycle.Append(fx.StopHook(client.Close))

		return client, nil
	}))
}
