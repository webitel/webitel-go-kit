# logger_client

Audit-log client that publishes JSON messages to a broker via a [Publisher].

## Wire-up

Pass any [Publisher] through [WithPublisher]. With RabbitMQ from this kit:

```go
fx.Options(
    rabbitmqfx.Module(rabbitmqfx.Config{URL: cfg.Pubsub.URL}),
    loggerclientfx.Module(),
)
```

Bind an object class in the service (`GetObjectedLogger`), then call `SendContext`.

## Contract

| Field | Value |
|-------|--------|
| Exchange | `logger` ([ExchangeName]) |
| Routing key | `logger.{domainId}.{object}` |
| Body | JSON [Message] |

Valid actions: `create`, `update`, `delete`. Action `read` is defined for symmetry but **rejected** by [ValidateMessage].

## Testing

```bash
cd infra/logger_client
go test -race ./...
```
