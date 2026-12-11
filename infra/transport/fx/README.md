# transportfx

fx module for the gRPC transport: runs a `grpcserver.Server` with the
application, registers its endpoint with `discoveryfx`, and provides client
connections and typed clients built with `grpcclient`.

```bash
go get github.com/webitel/webitel-go-kit/infra/transport/fx
```

Config fields and options are described in the
[transport README](../README.md).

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
	transportfx.Conn("discovery:///storage", grpcclient.Config{}),
	transportfx.Client("discovery:///storage", storagepb.NewFileServiceClient),
	fx.Invoke(func(s *grpcserver.Server, h *handler.Cases) { casespb.RegisterCasesServer(s, h) }),
).Run()
```

## Server

`Server(cfg, opts...)` takes from the graph:

| Value | Used as |
|---|---|
| `*logging.Logger` (optional) | `grpcserver.WithLogger` |
| `grpcserver.AuthFunc` | `grpcserver.WithAuth`; without it pass `grpcserver.WithoutAuth()` |
| `*health.Registry` (optional) | `grpcserver.WithHealth`, drained on stop |
| `grpcserver.Option` in the group `grpcserver.options` | applied before `opts` |

Do not add `healthfx.Shutdown()`. Set `fx.StopTimeout` to at least
`DrainHold + ShutdownTimeout`, 30s with the defaults.

## Connections and clients

`Conn(target, cfg, opts...)` provides a `*grpc.ClientConn` named
`grpcclient:<target>` and closes it after the server has stopped.
`Client(target, newClient)` provides a typed client over the `Conn` of the
same target.
