# ftsfx

fx module of `infra/webitel/fts`: provides `*fts.Client` on top of the
`fts.Publisher` of the graph.

## Usage

The module does not own the publisher and does not close it: the service puts
its publisher into the graph as `fts.Publisher`. A service with one publisher
for fts and logger registers it once for both interfaces:

```go
import (
    ftsfx "github.com/webitel/webitel-go-kit/infra/webitel/fts/fx"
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

Without `fts.Publisher` in the graph the application does not start: `fx.New`
fails with the missing type.

## Tests

```sh
cd infra/webitel/fts/fx
GOWORK=off go test -race ./...
```
