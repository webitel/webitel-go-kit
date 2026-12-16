# authfx

Authorization of gRPC calls for an fx application. The module opens the
connection to go.webitel.app with `auth.Dial`, closes it on stop, and provides
`*auth.Client`. Given a `WebitelAPI` it also provides `*auth.Authorizer` and a
`grpcserver.AuthFunc` for `transportfx.Server`.

The graph must contain a `discovery.DiscoveryProvider`, for example from
`discoveryfx.Module`. A `*logging.Logger` is optional.

## Usage

```go
import (
    discoveryfx "github.com/webitel/webitel-go-kit/infra/discovery/fx"
    transportfx "github.com/webitel/webitel-go-kit/infra/transport/fx"
    authfx "github.com/webitel/webitel-go-kit/infra/webitel/auth/fx"
)

fx.New(
    discoveryfx.Module(discoveryfx.Config{ /* ... */ }),
    authfx.Module(authfx.Config{}, auditpb.WebitelAPI),
    transportfx.Server(grpcserver.Config{ /* ... */ }),
    fx.Invoke(registerHandlers),
)
```

`auditpb.WebitelAPI` is the variable that `protoc-gen-go-webitel` generates in
the service package. An invalid value makes `fx.New` fail at startup. Health and
reflection already skip auth; other public methods go to
`grpcserver.WithPublicMethods`.

A service without a `WebitelAPI` passes `nil` and provides the `AuthFunc` itself:

```go
fx.Provide(func(c *auth.Client) grpcserver.AuthFunc { return c.Authenticate })
```

## Config

| Field | Default | Meaning |
|---|---|---|
| `Service` | `go.webitel.app` | discovery name of the auth service |
| `TLS` | zero (no TLS) | `grpcclient.TLS` of the connection |
| `CacheTTL` | 10s | session cache TTL |
| `DisableCache` | false | turns the session cache off |
| `CacheSize` | 10000 | max cached sessions |
| `CallTimeout` | 5s | timeout of one `UserInfo` call |

## Testing

```bash
cd infra/webitel/auth/fx
GOWORK=off go vet ./...
GOWORK=off go test -race ./...
```
