# loggerfx

fx module of `infra/webitel/logger`: provides `*logger.Client` on top of the
`logger.Publisher` of the graph.

## Usage

The module does not own the publisher and does not close it: the service puts
its publisher into the graph as `logger.Publisher`.

```go
import (
    "go.uber.org/fx"

    "github.com/webitel/webitel-go-kit/infra/webitel/logger"
    loggerfx "github.com/webitel/webitel-go-kit/infra/webitel/logger/fx"
)

fx.New(
    fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(new(logger.Publisher)))),
    loggerfx.Module(),
    fx.Invoke(func(c *logger.Client) { /* ... */ }),
)
```

A service that shares one publisher between logger and fts lists both
interfaces in `fx.As`; see the example in the README of
[`ftsfx`](../../fts/fx/README.md).

The client is created with `logger.New(p)` and no options; a service that
needs options calls `logger.New` itself instead of using the module.

Without `logger.Publisher` in the graph the application fails to start, and the
error names the missing type.

## Tests

```sh
cd infra/webitel/logger/fx
GOWORK=off go test -race ./...
```
