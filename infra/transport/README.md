# Webitel Transport

Transport for Webitel services: a gRPC server with the shared defaults
(`grpcserver`), a gRPC client with discovery, retries and error conversion
(`grpcclient`), an in-memory test server (`grpcserver/grpcservertest`), the
endpoint helpers used by service discovery (`endpoint`), an egress policy for
connections to tenant addresses (`egress`) and an HTTP client (`httpclient`).

```bash
go get github.com/webitel/webitel-go-kit/infra/transport
```

To start and stop the server and the client connections with fx, see
[`infra/transport/fx`](fx/README.md).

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

## gRPC client

`grpcclient.Dial` returns a `*grpc.ClientConn` with TLS from PEM files,
OpenTelemetry, keepalive, retries on `UNAVAILABLE` and round robin over the
discovery instances. A failed call returns a `pkg/errors` value with the code
and ID the server sent.

```go
conn, err := grpcclient.Dial("discovery:///storage",
	grpcclient.Config{
		TLS: grpcclient.TLS{Enabled: true, CA: "/certs/ca.pem", Cert: "/certs/tls.crt", Key: "/certs/tls.key"},
	},
	grpcclient.WithDiscovery(d),
	grpcclient.WithLogger(log),
	grpcclient.WithForwardedToken(auth.TokenHeader),
)
if err != nil {
	return err
}
defer conn.Close()

client := storagepb.NewStorageClient(conn)
```

| Field | Default | Meaning |
|---|---|---|
| `TLS.Enabled` | `false` | TLS on; `CA` is then required, `Cert` and `Key` turn on mutual TLS |
| `TLS.ServerName` | host of the target | host name the server certificate is verified for |
| `Timeout` | 10s | deadline of a unary call that has none |
| `MaxRecvMsgSize` | 4 MiB | bytes |

### Choose an instance

`WithSelector` narrows the instances of a connection, the context narrows one
call. A call that no instance matches fails with `UNAVAILABLE`.

```go
grpcclient.WithSelector(discovery.MinVersion("26.2.0"))

ctx = discovery.ContextWithInstance(ctx, instanceID)
```

## Egress policy

For a target a tenant can set, such as a webhook URL, `egress.Policy` refuses
loopback, link-local, reserved and, unless allowed, private addresses after name
resolution. A refused call fails with an error that wraps `egress.ErrDenied`.
Headers from `WithHeaders` and `WithForwardedHeaders` reach the tenant too.

```go
conn, err := grpcclient.Dial(tenantTarget, grpcclient.Config{},
	grpcclient.WithEgressPolicy(egress.Policy{}),
)
```

`Allow` keeps addresses, prefixes and host names reachable; a host name is
trusted with whatever it resolves to. Ports and inclusive ranges after a colon
limit an entry to them; an IPv6 address with ports goes in brackets:

```yaml
egress:
  allow:
    - 10.20.0.0/16
    - db.internal:5432,6432
    - .svc.cluster.local:80,8000-8099
    - "[fd00::/8]:443"
```

In an environment variable entries are separated by whitespace:

```go
// EGRESS_ALLOW="db.internal:5432,6432 10.0.5.0/24:8000-8099 [fd00::1]:443"
allow, err := egress.ParseAllow(os.Getenv("EGRESS_ALLOW"))

policy := egress.Policy{Allow: allow}
```

## HTTP client

`httpclient.New` returns a client with timeouts, a response size limit,
redirect rules, TLS from PEM files and OpenTelemetry. Its errors carry the URL
without query values and passwords; an SDK that takes an `*http.Client` gets
`client.Client`.

```go
client, err := httpclient.New(httpclient.Config{
	TLS: httpclient.TLS{CA: "/certs/ca.pem", Cert: "/certs/tls.crt", Key: "/certs/tls.key"},
}, httpclient.WithInternalTargets())
```

For a URL from tenant data the egress policy checks every dialed address,
redirects included, the response is limited to 32 MiB and no trace context is
sent:

```go
client, err := httpclient.New(httpclient.Config{},
	httpclient.WithEgressPolicy(egress.Policy{}),
)
```

| Option | Default |
|---|---|
| `Config.DialTimeout`, `Config.TLSHandshakeTimeout` | 10s |
| `Config.ResponseHeaderTimeout` | 30s |
| `Config.IdleConnTimeout` | 90s |
| `WithMaxResponseBytes` | 32 MiB with a policy, none otherwise |
| `WithRedirects` | 5 |
| `WithSensitiveHeaders` | none |
| `WithRetry` | off; a zero `RetryPolicy` retries idempotent methods on 429 and 502–504, 3 attempts |
| `WithProxy` | none |

### Proxy

```go
proxy := httpclient.FromEnvironment()
proxy.File = "/etc/webitel/proxy.yaml" // http_proxy, https_proxy, no_proxy; reread every minute

client, err := httpclient.New(cfg, httpclient.WithEgressPolicy(policy), httpclient.WithProxy(proxy))
```

With a policy the target is checked before the request goes to the proxy.
`httpclient.HookDefaultTransport(proxy, log)` sets the same proxy, without the
policy, on `http.DefaultTransport` for SDKs.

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
