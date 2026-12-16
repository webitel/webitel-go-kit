# Webitel Transport

gRPC transport for Webitel services: a server with the shared defaults
(`grpcserver`), an in-memory test server (`grpcserver/grpcservertest`) and the
endpoint helpers used by service discovery (`endpoint`).

```bash
go get github.com/webitel/webitel-go-kit/infra/transport
```

## gRPC server

`grpcserver.Server` serves with TLS from reloaded PEM files, OpenTelemetry,
error mapping to the API Gateway format, panic recovery, protovalidate checks
and a bounded graceful stop. `New` requires `WithAuth` or `WithoutAuth`; the
context the auth function returns goes to the handler.

```go
srv, err := grpcserver.New(cfg,
	grpcserver.WithLogger(log),
	grpcserver.WithHealth(reg),
	grpcserver.WithAuth(authenticate), // func(ctx) (context.Context, error)
	grpcserver.WithPublicMethods("/contacts.v1.Contacts/Ping"),
)
if err != nil {
	return err
}
contactspb.RegisterContactsServer(srv, handler{})

if err := srv.Start(ctx); err != nil {
	return err
}
endpoint, err := srv.Endpoint() // "grpcs://10.0.0.5:8080", register it in discovery

select {
case <-ctx.Done():
case <-srv.Done(): // srv.Err() tells why
}
return srv.Stop(stopCtx)
```

| Config field | Default | Meaning |
|---|---|---|
| `Addr` | required | listen address `host:port` |
| `Advertise` | listen address | `host:port` for discovery |
| `TLS.Enabled`, `TLS.CA`, `TLS.Cert`, `TLS.Key` | off | PEM file paths, re-read every minute |
| `TLS.ClientAuth` | `ClientCertNone` | or `ClientCertVerifyIfGiven`, `ClientCertRequire` |
| `MaxRecvMsgSize`, `MaxSendMsgSize` | 4 MiB | |
| `ShutdownTimeout` | 10s | graceful stop before a forced one |
| `Reflection` | `false` | |
| `TrustedProxies` | none | peers whose `X-Forwarded-For` `ClientIP(ctx)` trusts |

### Service methods

`WithServiceMethods` lets methods skip auth, so the client certificate checked
by `WithAuthzPolicy` is the only check. `VerifiedPeer(ctx)` returns that
certificate.

```go
grpcserver.WithAuthzPolicy(grpcserver.AuthzPolicy{
	Name: "contacts",
	Allow: []grpcserver.AuthzRule{
		{Name: "gateway", Principals: []string{"im-gateway"}, Methods: []string{"/contacts.v1.Internal/*"}},
		{Name: "users", Principals: []string{""}, Methods: []string{"/contacts.v1.Contacts/*"}}, // "" is a call without a certificate
	},
}),
grpcserver.WithServiceMethods("/contacts.v1.Internal/Merge"),
```

## Testing services

`grpcservertest.New` serves on an in-memory listener with the real interceptor
chain and returns a connection; `t.Cleanup` closes both.

```go
conn := grpcservertest.New(t, func(s grpc.ServiceRegistrar) {
	storagepb.RegisterStorageServer(s, handler{})
}, grpcserver.WithAuth(authenticate))

_, err := storagepb.NewStorageClient(conn).GetFile(t.Context(), &storagepb.GetFileRequest{Id: 7})
require.Equal(t, codes.NotFound, status.Code(err))
```
