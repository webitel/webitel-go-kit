# aifx

fx module of [`infra/webitel/ai`](..): opens the connection to AI Hub with
`ai.Dial`, closes it on stop, and provides `*ai.Client`.

The graph must contain a `discovery.DiscoveryProvider`, for example from
`discoveryfx.Module`. A `*logging.Logger` is optional.

## Usage

```go
import (
    discoveryfx "github.com/webitel/webitel-go-kit/infra/discovery/fx"
    aifx "github.com/webitel/webitel-go-kit/infra/webitel/ai/fx"
)

fx.New(
    discoveryfx.Module(discoveryfx.Config{ /* ... */ }),
    aifx.Module(aifx.Config{}),
    fx.Invoke(func(c *ai.Client) { /* ... */ }),
)
```

Every call needs the `x-webitel-access` token. Put it into the outgoing metadata,
or let the client forward the token of the incoming call, which needs TLS:

```go
aifx.Module(aifx.Config{TLS: tls}, grpcclient.WithForwardedToken("x-webitel-access"))
```

Any other option of `grpcclient` can be passed the same way.

## Config

| Field | Default | Meaning |
|---|---|---|
| `Service` | `webitel-ai-hub` | discovery name of AI Hub |
| `TLS` | zero (no TLS) | `grpcclient.TLS` of the connection |
| `Timeout` | 310s | timeout of a unary call without a deadline |

## Testing

```bash
cd infra/webitel/ai/fx
go vet ./...
go test -race ./...
```
