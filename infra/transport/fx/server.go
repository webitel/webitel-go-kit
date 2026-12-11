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

// Server drains the health registry before it stops the server, so
// healthfx.Shutdown is not needed with it.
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

			// fx rolls a failed start back with the start ctx; skip the drain then.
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
