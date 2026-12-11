# auth

Authentication and authorization of gRPC calls for Webitel services.

The access token (`x-webitel-access`) is exchanged for a `Session` through
`Auth.UserInfo` of go.webitel.app. Both entry points have the shape of
go-grpc-middleware's `AuthFunc` and plug into `grpcserver.WithAuth` of `infra/transport`:

- `Client.Authenticate`: puts the session into the context. For services without `WebitelAPI`.
- `Authorizer.Authorize`: also checks licenses and obac against the generated `WebitelAPI`.

## Usage

```go
import (
    authgrpc "buf.build/gen/go/webitel/webitel-go/grpc/go/_gogrpc"
    "github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
    "github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
)

// Dial connects to go.webitel.app through service discovery.
client, err := auth.Dial(discovery, grpcclient.Config{
    TLS: grpcclient.TLS{Enabled: true, CA: "/etc/webitel/ca.pem"},
})
if err != nil {
    return err
}
defer client.Close()

authorizer, err := auth.NewAuthorizer(client, auditpb.WebitelAPI)
if err != nil {
    return err
}

srv, err := grpcserver.New(grpcserver.Config{Addr: ":8080"}, grpcserver.WithAuth(authorizer.Authorize))
```

With an own connection, `auth.New(authgrpc.NewAuthClient(conn))` builds the client; `Close` then leaves the connection to the caller.

Public methods are passed to `grpcserver.WithPublicMethods`; health and reflection skip auth by default.
A method without an `access` option in the proto needs the create permission.

In a handler:

```go
s, _ := auth.SessionFromContext(ctx)
if !s.HasPermission("some_permission") { /* ... */ }
if auth.RequiresRBAC(ctx) {
    // restrict records to s.ACLRoles()
}
```

`RequiresRBAC(ctx)` answers for the method being served and returns `true` when there
is no rule in the context. For a parent object use `s.RequiresRBAC(class, action)`.

## Errors

Exported `Err*` variables (see `errors.go`) with a gRPC code and an ID each. Check with
`errors.Is`; `ErrLicense` and `ErrPermission` carry `ValueLicenses` and `ValueClass`.

## Connection

`Dial` uses `grpcclient.Dial`. TLS comes from `cfg.TLS`; retries, client spans and metrics are
grpcclient defaults that `Dial` does not change. `WithCallTimeout` sets the deadline of each
`UserInfo` call. With TLS the resolver takes the `grpcs` endpoint and falls back to `grpc`, which
is what go.webitel.app registers today; without TLS it takes `grpc` only.
`WithService` changes the discovery name (default `go.webitel.app`), `WithLogger` sets the logger
of the connection, `WithDialOptions` adds gRPC dial options.

## Caching

A session is cached for `WithCacheTTL` (default 10s, `0` disables the cache), up to
`WithCacheSize` entries. A revoked token stays valid for up to the TTL. Call `Close` when done.
