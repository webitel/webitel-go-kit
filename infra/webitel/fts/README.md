# fts

Publishes object changes (create, update, delete) to the `fts-stock` exchange,
from which webitel-fts indexes them. `Client` publishes through a `Publisher`,
for example `rabbitmq.Publisher` of `infra/pubsub/rabbitmq`.

## Usage

```go
pub, err := rabbitmq.NewPublisher(conn, cfg, log)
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
