# ftsfx

fx module of `infra/webitel/fts`: provides `*fts.Client` on top of the
`fts.Publisher` of the graph. The module does not close the publisher.

## Usage

```go
fx.New(
    fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(new(fts.Publisher)))),
    ftsfx.Module(),
    fx.Invoke(func(c *fts.Client) { /* ... */ }),
)
```

`newRabbitPublisher` returns a `rabbitmq.Publisher` of `infra/pubsub/rabbitmq`.

To share one publisher with `logger`, register it for both interfaces;
`fx.Self()` keeps the concrete publisher in the graph:

```go
fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(fx.Self(), new(fts.Publisher), new(logger.Publisher))))
```
