package transportfx

import (
	"context"
	"fmt"

	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/health"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Component is the instrumentation scope of the module's own log records.
const Component logging.Component = "github.com/webitel/webitel-go-kit/infra/transport/fx"

type serverParams struct {
	fx.In

	Lifecycle  fx.Lifecycle
	Shutdowner fx.Shutdowner
	Logger     *logging.Logger     `optional:"true"`
	Auth       grpcserver.AuthFunc `optional:"true"`
	Health     *health.Registry    `optional:"true"`
	Options    []grpcserver.Option `group:"grpcserver.options"`
	Conns      []connMarker        `group:"transportfx.conns"`
}

type serverResult struct {
	fx.Out

	Server   *grpcserver.Server
	Endpoint discovery.Endpoint `group:"discovery.endpoints"`
}

// Server provides *grpcserver.Server, starts it on the application's start
// and stops it on stop, draining the health registry first; the connections
// of [Conn] close after it. It reads from the graph an optional
// *logging.Logger, an optional grpcserver.AuthFunc, an optional
// *health.Registry and grpcserver.Option values of the "grpcserver.options"
// group. It adds the server's endpoint to the "discovery.endpoints" group.
//
// Options apply in this order: the graph values, the group, then opts; the
// last one wins, so grpcserver.WithoutAuth in opts overrides an AuthFunc of
// the graph. Without an AuthFunc and without grpcserver.WithoutAuth the
// application fails to build.
//
// If the server stops serving before the application stops, the module calls
// fx.Shutdowner with exit code 1; grpcserver logs the serve error.
func Server(cfg grpcserver.Config, opts ...grpcserver.Option) fx.Option {
	return fx.Options(
		fx.Provide(func(p serverParams) (serverResult, error) {
			return newServer(cfg, opts, p)
		}),
		fx.Invoke(func(*grpcserver.Server) {}),
	)
}

func newServer(cfg grpcserver.Config, opts []grpcserver.Option, p serverParams) (serverResult, error) {
	var all []grpcserver.Option
	if p.Logger != nil {
		all = append(all, grpcserver.WithLogger(p.Logger))
	}

	if p.Auth != nil {
		all = append(all, grpcserver.WithAuth(p.Auth))
	}

	if p.Health != nil {
		all = append(all, grpcserver.WithHealth(p.Health))
	}

	all = append(all, p.Options...)
	all = append(all, opts...)

	s, err := grpcserver.New(cfg, all...)
	if err != nil {
		return serverResult{}, fmt.Errorf("transportfx: %w", err)
	}

	log := logging.New(logging.WithComponent(Component))
	if p.Logger != nil {
		log = p.Logger.WithComponent(Component)
	}

	stopping := make(chan struct{})

	var startDone <-chan struct{}

	p.Lifecycle.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			startDone = ctx.Done()

			if err := s.Start(ctx); err != nil {
				return err
			}

			go watch(s, log, p.Shutdowner, stopping)

			return nil
		},
		OnStop: func(ctx context.Context) error {
			close(stopping)

			// fx rolls a failed start back with the start ctx. The start
			// has failed, so the drain is skipped whether or not the
			// instance got registered.
			rollback := startDone != nil && ctx.Done() == startDone

			// With Serve already gone nothing answers during a drain.
			serving := true

			select {
			case <-s.Done():
				serving = false
			default:
			}

			if p.Health != nil && !rollback && serving {
				if err := p.Health.Shutdown(ctx); err != nil {
					log.ErrorCtx(ctx, "drain health registry", logging.Err(err))
				}
			}

			return s.Stop(ctx)
		},
	})

	return serverResult{Server: s, Endpoint: s.Endpoint}, nil
}

// watch asks the application to exit when the server stops serving before the
// application stops.
func watch(s *grpcserver.Server, log *logging.Logger, sd fx.Shutdowner, stopping <-chan struct{}) {
	select {
	case <-stopping:
		return
	case <-s.Done():
	}

	select {
	case <-stopping:
		return
	default:
	}

	ctx := context.Background()
	log.InfoCtx(ctx, "grpc server stopped serving; shutting down")

	if err := sd.Shutdown(fx.ExitCode(1)); err != nil {
		log.ErrorCtx(ctx, "request application shutdown", logging.Err(err))
	}
}
