# fts

Publishes object changes (create, update, delete) to the `fts-stock` exchange,
from which webitel-fts indexes them.

## Usage

`Client` publishes through a `Publisher`; `rabbitmq.Publisher` of
`infra/pubsub/rabbitmq` satisfies it, and adds the trace context itself.

```go
pub, err := rabbitmq.NewPublisher(conn, cfg, log) // conn: *rabbitmq.Connection, log: *logging.Logger
if err != nil {
    return err
}

c, err := fts.New(pub)
if err != nil {
    return err
}

err = c.Create(ctx, domainID, "cases", id, doc)
err = c.Update(ctx, domainID, "cases", id, doc)
err = c.Delete(ctx, domainID, "cases", id)
```

`id` is any value printable as a string (`int64`, `string`); `doc` is any
JSON-encodable value.

## Message format

| | |
|---|---|
| Exchange | `fts-stock` (declared by webitel-fts) |
| Routing key | `create`, `update`, `delete` |
| Body | JSON |

| Field | Type | Notes |
|---|---|---|
| `id` | string | always a string; a number is accepted when decoding |
| `domain_id` | number | omitted when 0 |
| `object_name` | string | omitted when empty |
| `date` | number | omitted when 0 |
| `body` | object | the document; absent for `delete` |

## Context

The context reaches the publication, so its cancellation cancels it. To publish
after the response to the client has been sent, pass
`context.WithoutCancel(ctx)` with its own timeout: the trace context is kept.

```go
pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
defer cancel()

err := c.Create(pubCtx, domainID, "cases", id, doc)
```

## Tests

```sh
GOWORK=off go test -race ./...
```
