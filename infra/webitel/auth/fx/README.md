# authfx

Authorization of gRPC calls for an fx application. The module opens the
connection to go.webitel.app with `auth.Dial` (`discovery:///go.webitel.app`
through `grpcclient`), closes it on stop, and provides `*auth.Client`. Given a
`WebitelAPI` it also provides `*auth.Authorizer` and a `grpcserver.AuthFunc`
(`Authorizer.Authorize`), which `transportfx.Server` picks up. A service without
`WebitelAPI` passes `nil` and gets only the client; it supplies its own
`grpcserver.AuthFunc`, for example `Client.Authenticate`.

The graph must contain a `discovery.DiscoveryProvider`, for example from
`discoveryfx.Module`. A `*logging.Logger` in the graph is optional and goes to
`auth.Dial`.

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
reflection already skip auth. Other public methods are passed to the server:

```go
transportfx.Server(cfg, grpcserver.WithPublicMethods("/pkg.Svc/Method"))
```

A service without a `WebitelAPI` passes `nil` and provides the `AuthFunc` itself:

```go
fx.Provide(func(c *auth.Client) grpcserver.AuthFunc { return c.Authenticate })
```

With a `WebitelAPI` the module already provides one, and a second `AuthFunc` makes
`fx.New` fail.

To add a check on top of the provided one, wrap it with `fx.Decorate`:

```go
fx.Decorate(func(next grpcserver.AuthFunc) grpcserver.AuthFunc {
    return func(ctx context.Context) (context.Context, error) {
        ctx, err := next(ctx)
        if err != nil {
            return nil, err
        }

        return ctx, checkTenant(ctx)
    }
})
```

## Config

| Field | Default | Meaning |
|---|---|---|
| `Service` | `go.webitel.app` | discovery name of the auth service |
| `TLS` | zero (no TLS) | `grpcclient.TLS`: `Enabled`, `CA`, `Cert`, `Key` PEM files, reloaded on change; `ServerName` is the host name the server certificate is verified for, by default `Service` |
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

The tests use `fxtest` with a discovery provider whose `GetWatcher` returns an
error: gRPC builds the resolver on the first RPC, and only the close-on-stop
test makes one, which must fail on the closed connection.
