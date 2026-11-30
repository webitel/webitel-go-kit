// Package rabbitmqfx wires a RabbitMQ connection and publisher into an fx
// application. The module dials on construction (unless LazyConnect), closes
// the publisher then the connection on stop, and optionally registers an
// informational health check via Ping.
package rabbitmqfx

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/health"
	"github.com/webitel/webitel-go-kit/infra/pubsub/rabbitmq"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Config for Module. URL maps from appconfig.Pubsub.URL.
type Config struct {
	URL            string
	ConnectTimeout time.Duration
	WriteTimeout   time.Duration
	LazyConnect    bool
	RegisterHealth bool
}

func (c Config) options(extra []rabbitmq.ConfigOption) []rabbitmq.ConfigOption {
	opts := make([]rabbitmq.ConfigOption, 0, 3+len(extra))
	if c.ConnectTimeout > 0 {
		opts = append(opts, rabbitmq.WithConnectTimeout(c.ConnectTimeout))
	}
	if c.WriteTimeout > 0 {
		opts = append(opts, rabbitmq.WithWriteTimeout(c.WriteTimeout))
	}
	if c.LazyConnect {
		opts = append(opts, rabbitmq.WithLazyConnect(true))
	}

	return append(opts, extra...)
}

type connParams struct {
	fx.In

	Lifecycle fx.Lifecycle
	Logger    *logging.Logger  `optional:"true"`
	Health    *health.Registry `optional:"true"`
}

type pubParams struct {
	fx.In

	Lifecycle fx.Lifecycle
	Logger    *logging.Logger `optional:"true"`
}

// Module provides *rabbitmq.Connection and rabbitmq.Publisher.
func Module(cfg Config, opts ...rabbitmq.ConfigOption) fx.Option {
	return fx.Module("rabbitmq",
		fx.Provide(func(p connParams) (*rabbitmq.Connection, error) {
			return provideConnection(cfg, p, opts)
		}),
		fx.Provide(func(conn *rabbitmq.Connection, p pubParams) (rabbitmq.Publisher, error) {
			return providePublisher(conn, p)
		}),
		fx.Invoke(func(rabbitmq.Publisher) {}),
	)
}

func provideConnection(cfg Config, p connParams, opts []rabbitmq.ConfigOption) (*rabbitmq.Connection, error) {
	rmqCfg, err := rabbitmq.NewConfig(cfg.URL, cfg.options(opts)...)
	if err != nil {
		return nil, fmt.Errorf("create rabbitmq config: %w", err)
	}

	conn, err := rabbitmq.NewConnection(rmqCfg, p.Logger)
	if err != nil {
		return nil, fmt.Errorf("create rabbitmq connection: %w", err)
	}

	p.Lifecycle.Append(fx.Hook{
		OnStop: func(context.Context) error {
			return conn.Close()
		},
	})

	if cfg.RegisterHealth && p.Health != nil {
		p.Health.Informational(health.SystemRabbitMQ, conn.Ping)
	}

	return conn, nil
}

func providePublisher(conn *rabbitmq.Connection, p pubParams) (rabbitmq.Publisher, error) {
	pubCfg, err := rabbitmq.NewPublisherConfig()
	if err != nil {
		return nil, fmt.Errorf("create rabbitmq publisher config: %w", err)
	}

	pub, err := rabbitmq.NewPublisher(conn, pubCfg, p.Logger)
	if err != nil {
		return nil, fmt.Errorf("create rabbitmq publisher: %w", err)
	}

	// Append after connection so OnStop closes the publisher first (LIFO).
	p.Lifecycle.Append(fx.Hook{
		OnStop: func(context.Context) error {
			return pub.Close()
		},
	})

	return pub, nil
}
