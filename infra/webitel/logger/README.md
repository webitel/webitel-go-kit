# logger

Publishes the audit log of object changes (create, update, delete) to the
`logger` exchange, from which the logger service stores it.

## Usage

`Client` publishes through a `Publisher`; `rabbitmq.Publisher` of
`infra/pubsub/rabbitmq` satisfies it, and adds the trace context itself.

```go
pub, err := rabbitmq.NewPublisher(conn, cfg, log) // conn: *rabbitmq.Connection, log: *logging.Logger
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

msg, err := logger.NewUpdateMessage(userID, userIP, recordID, record)
if err != nil {
    return err
}

_, err = cases.Send(ctx, domainID, msg)
```

`NewCreateMessage` and `NewDeleteMessage` build the other actions. `Client.Send`
takes the object class as an argument instead of `ForObject`.

`Send` validates the message, writes a new `operationId` into it and publishes
it.

## Message format

| | |
|---|---|
| Exchange | `logger` |
| Routing key | `logger.<domainID>.<objClass>` |
| Body | JSON |

```json
{
  "records": [{"id": "7", "newState": {"name": "x"}}],
  "requiredFields": {
    "userId": 10,
    "userIp": "10.0.0.1",
    "date": 1733400000,
    "action": "update",
    "operationId": "7b0f7e0e-4c63-4d2c-9a43-3f3b4d6c1a11"
  }
}
```

`ValidateMessage` rejects a message when:

- `userIp` is empty;
- `userId` is not greater than 0;
- `date` is not greater than 0;
- `action` is not `create`, `update` or `delete`;
- `records` is nil for `create` and `update`.

`domainID` must be greater than 0 and the object class must not be empty.

## Context

The context reaches the publication, so its cancellation cancels it. To publish
after the response to the client has been sent, pass
`context.WithoutCancel(ctx)` with its own timeout: the trace context is kept.

```go
pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
defer cancel()

_, err := cases.Send(pubCtx, domainID, msg)
```

## Tests

```sh
GOWORK=off go test -race ./...
```
