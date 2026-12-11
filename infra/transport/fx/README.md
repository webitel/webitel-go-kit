# transportfx

fx module for the gRPC transport: starts and stops a `grpcserver.Server`, and
provides client connections and typed clients built with `grpcclient`.

```bash
go get github.com/webitel/webitel-go-kit/infra/transport/fx
```

Requires Go 1.26. Server and client options, config fields and defaults are
described in the [transport README](../README.md).

## Example

```go
fx.New(
	fx.StopTimeout(30*time.Second),
	healthfx.Module(healthfx.Config{HTTPAddr: cfg.Health.Addr}),
	discoveryfx.Module(discoveryfx.Config{Addr: cfg.Consul.Addr, Name: "cases"}),
	authfx.Module(authfx.Config{}, casespb.WebitelAPI),
	fx.Provide(func(a *auth.Authorizer) grpcserver.AuthFunc { return a.Authorize }),
	transportfx.Server(grpcserver.Config{
		Addr: cfg.GRPC.Addr,
		TLS: grpcserver.TLS{
			Enabled:    cfg.GRPC.TLS.Enabled,
			CA:         cfg.GRPC.TLS.CA,
			Cert:       cfg.GRPC.TLS.Cert,
			Key:        cfg.GRPC.TLS.Key,
			ClientAuth: grpcserver.ClientCertRequire,
		},
	}),
	transportfx.Conn("discovery:///storage",
		grpcclient.Config{TLS: grpcclient.TLS{
			Enabled: cfg.GRPC.TLS.Enabled,
			CA:      cfg.GRPC.TLS.CA,
			Cert:    cfg.GRPC.TLS.ClientCert,
			Key:     cfg.GRPC.TLS.ClientKey,
		}},
		grpcclient.WithForwardedToken(auth.TokenHeader), // needs TLS enabled
	),
	transportfx.Client("discovery:///storage", storagepb.NewFileServiceClient),
	fx.Invoke(registerHandlers),
).Run()
```

Register the handlers with an `fx.Invoke` that takes the server:

```go
func registerHandlers(s *grpcserver.Server, h *handler.Cases) {
	casespb.RegisterCasesServer(s, h)
}
```

## Server

`transportfx.Server(cfg, opts...)` provides `*grpcserver.Server`, starts it on
the application's start and stops it on stop. It reads from the graph:

| Value | Used as |
|---|---|
| `*logging.Logger` (optional) | `grpcserver.WithLogger` |
| `grpcserver.AuthFunc` (optional) | `grpcserver.WithAuth` |
| `*health.Registry` (optional) | `grpcserver.WithHealth`, and drained before `Stop` |
| `[]grpcserver.Option` in the group `grpcserver.options` | applied after the values above |

`opts` are applied last, so the last option wins: `grpcserver.WithoutAuth()` in
`opts` overrides an `AuthFunc` from the graph. Without an `AuthFunc` and without
`WithoutAuth()` the application fails to build.

To add options from another module, put them in the group:

```go
fx.Provide(fx.Annotate(
	func() grpcserver.Option { return grpcserver.WithPublicMethods("/cases.v1.Cases/Ping") },
	fx.ResultTags(`group:"grpcserver.options"`),
))
```

The server's endpoint (`grpc://host:port`, `grpcs://…` with TLS) goes to the
group `discovery.endpoints`, so `discoveryfx` registers it after the server
listens and deregisters it before the server stops.

Use one `Server` per application. For several listeners call `grpcserver.New`
without fx.

## Stop order and timeout

On stop the hooks run in this order: deregister from discovery, drain the
health registry (`Registry.Shutdown`, holds the node not-ready for
`DrainHold`), `grpcserver.Stop` (`GracefulStop`, forced after
`ShutdownTimeout`), then close the connections of `transportfx.Conn`. Handlers
can call downstream services until the server has stopped, whatever order the
options are listed in. With `transportfx.Server` do not add
`healthfx.Shutdown()`: the server drains the registry itself. Keep
`healthfx.Shutdown()` for applications without a server.

When a start hook after the server fails, fx rolls the start back and the
server stops without the drain. `app.Start` then returns the hook's error at
once if its ctx has a deadline or can be cancelled, as with `app.Run()`; with
`context.Background()` the drain still runs before the error comes back.

The server tells the rollback from a normal stop by the ctx: passing the same
cancellable ctx to `app.Start` and `app.Stop` skips the drain on a normal stop.
Use `app.Run()`, or separate contexts for start and stop.

All of it must fit into `fx.StopTimeout`:

```
fx.StopTimeout >= DrainHold + ShutdownTimeout + margin
```

With the defaults (`healthfx.DefaultDrainHold` 15s, `grpcserver.Config.ShutdownTimeout`
10s) that is 25s, so set `fx.StopTimeout(30*time.Second)`. The fx default is 15s
and cuts the stop short.

## Exit on a failed server

When `Serve` fails before the application stops, `grpcserver` logs the error
and the module calls `fx.Shutdowner` with exit code 1. That works only if
`main` waits for the application with `app.Run()`:

```go
func main() {
	fx.New( /* ... */ ).Run()
}
```

With `app.Start`, `signal.Notify` and `app.Stop` the shutdown request is never
read, and the process keeps running without a server.

## Connections and clients

`transportfx.Conn(target, cfg, opts...)` provides a `*grpc.ClientConn` to
`target` and closes it on stop, after the server has stopped. It reads an
optional `discovery.DiscoveryProvider` and an optional `*logging.Logger` from
the graph and passes them to `grpcclient.Dial` before `opts`. `cfg` is passed explicitly because one service
can call targets with mTLS and without TLS.

The connection is named `grpcclient:<target>` in the graph. A second `Conn` with
the same target fails the build.

`transportfx.Client(target, newClient)` provides the typed client over the
connection of the same target. Call it once per client type: one `Conn` can
serve any number of clients.

```go
transportfx.Conn("discovery:///storage", grpcclient.Config{}),
transportfx.Client("discovery:///storage", storagepb.NewFileServiceClient),
transportfx.Client("discovery:///storage", storagepb.NewMediaFileServiceClient),
```

To take the connection itself, use the name tag with the whole name quoted:

```go
type params struct {
	fx.In

	Conn *grpc.ClientConn `name:"grpcclient:discovery:///storage"`
}
```
