# loggerfx

fx module of `infra/webitel/logger`: provides `*logger.Client` on top of the
`logger.Publisher` of the graph. The module does not close the publisher.

## Usage

```go
fx.New(
    fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(new(logger.Publisher)))),
    loggerfx.Module(),
    fx.Invoke(func(c *logger.Client) { /* ... */ }),
)
```

To share one publisher with fts, list both interfaces in `fx.As`, as in the
README of [`ftsfx`](../../fts/fx/README.md).
