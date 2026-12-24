# logger

Publishes the audit log of object changes (create, update, delete) to the
`logger` exchange, from which the logger service stores it. `Client` publishes
through a `Publisher`, for example `rabbitmq.Publisher` of
`infra/pubsub/rabbitmq`.

## Usage

```go
pub, err := rabbitmq.NewPublisher(conn, cfg, log)
if err != nil {
    return err
}

c, err := logger.New(pub)
if err != nil {
    return err
}

cases, err := c.ForObject("cases")
if err != nil {
    return err
}

msg := logger.NewUpdateMessage(userID, userIP, recordID, record)

_, err = cases.Send(ctx, domainID, msg)
```

`NewCreateMessage` and `NewDeleteMessage` build the other actions. `Client.Send`
takes the object class as an argument instead of `ForObject`.

`SendAsync` publishes in the background (5 s timeout); call `Client.Close(ctx)`
on shutdown to wait for it.
