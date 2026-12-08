# Webitel Transport

gRPC transport for Webitel services: a server with the shared defaults
(`grpcserver`), an in-memory test server (`grpcserver/grpcservertest`) and the
endpoint helpers used by service discovery (`endpoint`).

```bash
go get github.com/webitel/webitel-go-kit/infra/transport
```

Requires Go 1.26. Importing `grpcserver` pulls in protovalidate (cel-go) and gRPC
authorization (envoy/xds protos) as dependencies.

## gRPC server

`grpcserver.Server` serves with TLS from reloaded PEM files, OpenTelemetry,
message size and keepalive limits, and a bounded graceful stop. Every call goes
through one chain, outermost first: real IP, logging, error mapping, panic
recovery, authz policy (if set), auth, validation, your interceptors.

### Start and stop without fx

```go
func run(ctx context.Context, cfg grpcserver.Config, log *logging.Logger,
	reg *health.Registry, provider discovery.DiscoveryProvider) error {
	srv, err := grpcserver.New(cfg,
		grpcserver.WithLogger(log),
		grpcserver.WithHealth(reg),
		grpcserver.WithAuth(authenticate),
		grpcserver.WithPublicMethods("/contacts.v1.Contacts/Ping"),
	)
	if err != nil {
		return err
	}
	contactspb.RegisterContactsServer(srv, handler{})

	if err := srv.Start(ctx); err != nil {
		return err
	}
	endpoint, err := srv.Endpoint() // "grpc://10.0.0.5:8080", "grpcs://…" with TLS
	if err != nil {
		return errors.Join(err, srv.Stop(ctx))
	}
	instance := &discovery.ServiceInstance{
		Id:        uuid.NewString(),
		Name:      "contacts",
		Endpoints: []string{endpoint},
	}
	if err := provider.Register(ctx, instance); err != nil {
		return errors.Join(err, srv.Stop(ctx))
	}

	select {
	case <-ctx.Done(): // shutdown signal
	case <-srv.Done(): // Serve failed
	}

	// Shutdown order: deregister, drain the health registry, stop the server.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return errors.Join(
		provider.Deregister(stopCtx, instance),
		reg.Shutdown(stopCtx),
		srv.Stop(stopCtx),
		srv.Err(),
	)
}
```

`New` validates the config and reads the TLS files but opens no listener.
Register services before `Start`. `Stop` drains calls and forces a stop after
`ShutdownTimeout`; the forced stop waits for handlers to return, so pass a ctx
with a timeout. When the ctx ends first, `Stop` returns its error and the forced
stop goes on in the background. It is safe to call twice.

### Config

Zero fields take the default.

| Field | Default | Meaning |
|---|---|---|
| `Addr` | required | listen address `host:port`; host `""`, `0.0.0.0` or `::` listens on every interface, port `0` picks a free one |
| `Advertise` | listen address | `host:port` registered in discovery; an unspecified host is replaced by the node's private IPv4, and `Endpoint()` fails when that is ambiguous, so set `Advertise` on multi-homed nodes |
| `TLS.Enabled` | `false` | serve TLS; `Cert` and `Key` are then required, `CA` too unless `ClientAuth` is `ClientCertNone` |
| `TLS.CA`, `TLS.Cert`, `TLS.Key` | | paths to PEM files, re-read every minute; `Cert` and `Key` must be in one directory |
| `TLS.ClientAuth` | `ClientCertNone` | `ClientCertNone`, `ClientCertVerifyIfGiven` (verified when sent) or `ClientCertRequire` (mTLS) |
| `MaxRecvMsgSize`, `MaxSendMsgSize` | 4 MiB | bytes |
| `ShutdownTimeout` | 10s | `GracefulStop` budget before a forced `Stop` |
| `Reflection` | `false` | registers reflection; keep it off on listeners reachable from outside the installation |
| `TrustedProxies` | none | `[]netip.Prefix` of peers whose forwarding headers `ClientIP` trusts |

Mapping from `appconfig.GRPCConn`: `Enabled = VerifyCerts`, `ClientAuth` is
`ClientCertRequire` when `MTLS` is set and `ClientCertNone` otherwise.

```go
func serverConfig(addr string, c appconfig.GRPCConn) grpcserver.Config {
	cfg := grpcserver.Config{
		Addr: addr,
		TLS: grpcserver.TLS{
			Enabled: c.VerifyCerts,
			CA:      c.CA,
			Cert:    c.Cert,
			Key:     c.Key,
		},
	}
	if c.MTLS {
		cfg.TLS.ClientAuth = grpcserver.ClientCertRequire
	}
	return cfg
}
```

### Auth

`New` requires `WithAuth(fn)` or `WithoutAuth()`; the last one passed wins.
`AuthFunc` is `func(ctx) (context.Context, error)`, so `auth.Client.Authenticate`
fits. The context it returns goes to the handler.

```go
func authenticate(ctx context.Context) (context.Context, error) {
	token := metadata.ValueFromIncomingContext(ctx, "x-webitel-access")
	if len(token) == 0 {
		return nil, errors.Unauthenticated("token is missing")
	}
	return context.WithValue(ctx, sessionKey{}, lookup(token[0])), nil
}
```

- `WithPublicMethods("/pkg.Service/Method", …)` skips auth for full method names.
  Health and reflection are always public.
- go-grpc-middleware's `AuthFuncOverride` is not honoured. Make per-method
  decisions with `WithPublicMethods`, or call `grpc.Method(ctx)` inside the
  `AuthFunc`.

### Trusted proxies and real IP

`ClientIP(ctx)` is the peer address, unless the peer is inside `TrustedProxies`:
then it is the address taken from `X-Forwarded-For`, or from `X-Real-IP` when
there is no `X-Forwarded-For`.

```go
cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
ip, ok := grpcserver.ClientIP(ctx) // in a handler
```

- A trusted proxy must set or overwrite `X-Real-IP` and overwrite or append to
  `X-Forwarded-For`; passing client headers through lets the client choose its address.
- `X-Forwarded-For` wins over `X-Real-IP`.
- An empty `X-Forwarded-For` line hides `X-Real-IP`: the server falls back to the
  peer address.
- An entry with a port (`1.2.3.4:5678`) is not an address: the proxy address is
  used.

### Service methods and authz policy

For calls between services, `WithAuthzPolicy` checks the client certificate before
auth, and `WithServiceMethods` lets the listed methods skip auth: only peers that
the policy allows can call them.

```go
srv, err := grpcserver.New(grpcserver.Config{
	Addr: ":8080",
	TLS: grpcserver.TLS{
		Enabled:    true,
		CA:         "/certs/ca.pem",
		Cert:       "/certs/tls.crt",
		Key:        "/certs/tls.key",
		ClientAuth: grpcserver.ClientCertVerifyIfGiven, // users without a certificate, services with one
	},
},
	grpcserver.WithAuth(authenticate),
	grpcserver.WithAuthzPolicy(grpcserver.AuthzPolicy{
		Name: "contacts",
		Allow: []grpcserver.AuthzRule{
			{
				Name:       "gateway-internal",
				Principals: []string{"im-gateway"},
				Methods:    []string{"/contacts.v1.Internal/*"},
			},
			{
				Name:       "users",
				Principals: []string{""}, // calls without a certificate
				Methods:    []string{"/contacts.v1.Contacts/*"},
			},
		},
	}),
	grpcserver.WithServiceMethods("/contacts.v1.Internal/Merge"),
)
```

- The policy applies to every method except health and reflection, public
  methods included.
- A call that no `Allow` rule matches, or that a `Deny` rule matches, fails with
  `PermissionDenied`. `Methods` are `/pkg.Service/Method` or `/pkg.Service/*`;
  a rule without `Methods` covers any method.
- `Principals` are matched against the certificate's URI SANs if it has any,
  else its DNS SANs, else its subject. `"im-*"` and `"*.svc"` match by prefix
  and suffix, `"*"` matches any certificate, `""` matches a call without one. A
  rule without `Principals` matches any peer. `Principals` need TLS with client
  certificates.
- `WithServiceMethods` requires `WithAuthzPolicy` and TLS with `ClientAuth` other
  than `ClientCertNone`. A method cannot be both public and a service method.
- Every `Allow` rule that covers a service method must list `Principals`, none of
  them `""` or `"*"`, whatever the `ClientAuth`.
- `VerifiedPeer(ctx)` returns the client's leaf certificate when its chain was
  verified.

### Errors and validation

Handlers return `pkg/errors` values; the client receives the API Gateway format
in the status message:

```json
{"id":"storage.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}
```

For server codes (`Unknown`, `Internal`, `Unavailable`, `DataLoss`, `Unimplemented`,
`DeadlineExceeded`) the `detail` is replaced by a generic text and the original goes
to the log and the span. A panic becomes `Internal` with the ID `api.process.panic`.

Requests are checked against their protovalidate rules after auth, so an
anonymous caller learns nothing about the schema. A violation becomes
`InvalidArgument` with the ID `api.process.bad_args` and the detail
`path: message; …`. The log record carries the attribute `validation.rule_ids`.

### Rate limit

There is no dedicated option: add the interceptor from `infra/ratelimit`. It runs
after auth, so a limit can key on the session.

```go
srv, err := grpcserver.New(cfg,
	grpcserver.WithAuth(authenticate),
	grpcserver.WithUnaryInterceptors(ratelimit.GrpcUnaryServerInterceptor(limiter)),
)
```

A client that retries `RESOURCE_EXHAUSTED` repeats the call with its own backoff
whatever the `RetryAfter`, so with a long one it most likely gets the same refusal.

### Other options

- `WithLogger(*logging.Logger)` sets the server logger.
- `WithHealth(*health.Registry)` registers a critical check of the listener at `Start`.
- `WithPublicEndpoint()` ignores the incoming trace context and baggage.
- `WithUnaryInterceptors` and `WithStreamInterceptors` run after the built-in ones.
  Use them rather than `grpc.UnaryInterceptor` in `WithServerOptions`, which runs
  outside logging, errors and recovery.

### grpc-go internal logs

The server leaves the process-wide grpc-go logger alone; by default grpc-go
prints only errors to stderr. To route its logs (connections, resolver,
transport, TLS reload) to `pkg/logging`, call `grpcadapter.Use` in `main` before
any other gRPC call. Use `pkg/logging` with the key-pair redaction (next
release): older versions log the certificate and key contents when a reload
finds them mismatched.

```go
import grpcadapter "github.com/webitel/webitel-go-kit/pkg/logging/adapters/grpc"

func main() {
	// Warn drops the connection state changes grpc-go logs at Info.
	grpcadapter.Use(logging.New(logging.WithLevel(logging.LevelWarn)))
	// …
}
```

### Traces of long streams

The gRPC OpenTelemetry plugin adds an "Inbound message" or "Outbound message"
event to the span for every stream message and it cannot be turned off, so a
long-lived stream makes a very large span. Drop such spans in the sampler by method.

## Testing services

`grpcservertest.New` serves on an in-memory listener with the real chain (no
auth unless you pass `WithAuth`) and returns a connection. The connection and the
server are closed by `t.Cleanup`.

```go
func TestGetFile(t *testing.T) {
	conn := grpcservertest.New(t, func(s grpc.ServiceRegistrar) {
		storagepb.RegisterStorageServer(s, handler{})
	}, grpcserver.WithAuth(authenticate))

	_, err := storagepb.NewStorageClient(conn).GetFile(t.Context(), &storagepb.GetFileRequest{Id: 7})
	require.Equal(t, codes.NotFound, status.Code(err))
}
```
