# ftsfx

fx module of `infra/webitel/fts`: provides `*fts.Client` on top of the
`fts.Publisher` of the graph.

## Usage

The module does not own the publisher and does not close it: the service puts
its publisher into the graph as `fts.Publisher`. A service with one publisher
for fts and logger registers it once for both interfaces:

```go
import (
    "go.uber.org/fx"

    "github.com/webitel/webitel-go-kit/infra/webitel/fts"
    ftsfx "github.com/webitel/webitel-go-kit/infra/webitel/fts/fx"
    "github.com/webitel/webitel-go-kit/infra/webitel/logger"
    loggerfx "github.com/webitel/webitel-go-kit/infra/webitel/logger/fx"
)

fx.New(
    fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(new(fts.Publisher), new(logger.Publisher)))),
    ftsfx.Module(),
    loggerfx.Module(),
    fx.Invoke(func(c *fts.Client) { /* ... */ }),
)
```

`newRabbitPublisher` returns a `rabbitmq.Publisher` from `infra/pubsub/rabbitmq`
or any value with `Publish(ctx, exchange, routingKey, body, headers)`. A service
that needs only fts annotates it with `fx.As(new(fts.Publisher))`.

A service that also needs the concrete publisher in the graph, for example to
close it on stop, keeps it with `fx.Self()`:

```go
fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(fx.Self(), new(fts.Publisher), new(logger.Publisher))))
```

The module never closes the publisher; the service closes it.

Without `fts.Publisher` in the graph the application fails to start, and the
error names the missing type.

## Tests

```sh
cd infra/webitel/fts/fx
GOWORK=off go test -race ./...
```
