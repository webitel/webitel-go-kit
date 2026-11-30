# rabbitmqfx

RabbitMQ connection and publisher for an fx application. The module dials on
construction (unless `LazyConnect`), closes the publisher then the connection on
stop, and optionally registers an informational health check via `Ping`.

The graph receives `*rabbitmq.Connection` and `rabbitmq.Publisher`.

## Usage

```go
import (
    rabbitmqfx "github.com/webitel/webitel-go-kit/infra/pubsub/rabbitmq/fx"
    healthfx "github.com/webitel/webitel-go-kit/infra/health/fx"
)

fx.New(
    healthfx.Module(healthfx.Config{HTTPAddr: cfg.Health.Addr}),
    rabbitmqfx.Module(rabbitmqfx.Config{
        URL:            cfg.Pubsub.URL,
        RegisterHealth: true,
    }),
    healthfx.Shutdown(),
)
```

`URL` is required. Zero timeouts leave rabbitmq defaults. Pass extra
`rabbitmq.ConfigOption` values after the config:

```go
rabbitmqfx.Module(cfg, rabbitmq.WithLazyConnect(true))
```

## Health

With `RegisterHealth: true` and a `*health.Registry` in the graph (for example
from `healthfx.Module`), the module registers
`Informational(SystemRabbitMQ)` using `Connection.Ping`. Without a registry the
flag is a no-op.

## Testing

```bash
cd infra/pubsub/rabbitmq/fx
go test -race ./...
```
