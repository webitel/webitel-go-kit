package grpcclient

import (
	"context"
	"crypto/tls"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/resolver/manual"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/pkg/errors"
	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestServiceConfig(t *testing.T) {
	const (
		lb         = `"loadBalancingConfig":[{"selector_round_robin":{}}]`
		throttling = `"retryThrottling":{"maxTokens":10,"tokenRatio":0.1}`
	)

	tests := []struct {
		name string
		p    RetryPolicy
		want string
	}{
		{
			name: "default",
			want: `{` + lb + `,"methodConfig":[{"name":[{}],"retryPolicy":{"maxAttempts":3,"initialBackoff":"0.1s","maxBackoff":"1s","backoffMultiplier":2,"retryableStatusCodes":[14]}}],` + throttling + `}`,
		},
		{
			name: "one attempt",
			p:    RetryPolicy{MaxAttempts: 1},
			want: `{` + lb + `,` + throttling + `}`,
		},
		{
			name: "codes",
			p:    RetryPolicy{Codes: []codes.Code{codes.Unavailable, codes.ResourceExhausted}},
			want: `{` + lb + `,"methodConfig":[{"name":[{}],"retryPolicy":{"maxAttempts":3,"initialBackoff":"0.1s","maxBackoff":"1s","backoffMultiplier":2,"retryableStatusCodes":[14,8]}}],` + throttling + `}`,
		},
		{
			name: "fractional backoff",
			p:    RetryPolicy{InitialBackoff: 250 * time.Millisecond},
			want: `{` + lb + `,"methodConfig":[{"name":[{}],"retryPolicy":{"maxAttempts":3,"initialBackoff":"0.25s","maxBackoff":"1s","backoffMultiplier":2,"retryableStatusCodes":[14]}}],` + throttling + `}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := serviceConfig(tt.p)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

type testService struct {
	testgrpc.UnimplementedTestServiceServer

	attempts   atomic.Int32
	emptyCall  func(ctx context.Context, attempt int32) error
	outputCall func(srv grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error
}

func (s *testService) StreamingOutputCall(_ *testgrpc.StreamingOutputCallRequest, srv grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
	if s.outputCall == nil {
		return nil
	}

	return s.outputCall(srv)
}

func (s *testService) EmptyCall(ctx context.Context, _ *testgrpc.Empty) (*testgrpc.Empty, error) {
	n := s.attempts.Add(1)
	if s.emptyCall != nil {
		if err := s.emptyCall(ctx, n); err != nil {
			return nil, err
		}
	}

	return &testgrpc.Empty{}, nil
}

func startServer(t *testing.T, svc testgrpc.TestServiceServer) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	s := grpc.NewServer()
	testgrpc.RegisterTestServiceServer(s, svc)

	go func() { _ = s.Serve(lis) }()

	t.Cleanup(s.Stop)

	return lis.Addr().String()
}

func dialTest(t *testing.T, target string, cfg Config, opts ...Option) testgrpc.TestServiceClient {
	t.Helper()

	conn, err := Dial(target, cfg, opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return testgrpc.NewTestServiceClient(conn)
}

func call(ctx context.Context, c testgrpc.TestServiceClient) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	_, err := c.EmptyCall(ctx, &testgrpc.Empty{})

	return err
}

func outputCall(ctx context.Context, c testgrpc.TestServiceClient) (grpc.ServerStreamingClient[testgrpc.StreamingOutputCallResponse], error) {
	return c.StreamingOutputCall(ctx, &testgrpc.StreamingOutputCallRequest{})
}

func TestDial_Retry(t *testing.T) {
	unavailable := func(context.Context, int32) error { return status.Error(codes.Unavailable, "down") }

	tests := []struct {
		name         string
		emptyCall    func(context.Context, int32) error
		opts         []Option
		wantCode     codes.Code
		wantAttempts int32
	}{
		{
			name: "retried until ok",
			emptyCall: func(_ context.Context, n int32) error {
				if n == 1 {
					return status.Error(codes.Unavailable, "down")
				}

				return nil
			},
			wantCode:     codes.OK,
			wantAttempts: 2,
		},
		{
			name:         "default attempts",
			emptyCall:    unavailable,
			wantCode:     codes.Unavailable,
			wantAttempts: 3,
		},
		{
			name:         "one attempt",
			emptyCall:    unavailable,
			opts:         []Option{WithRetry(RetryPolicy{MaxAttempts: 1})},
			wantCode:     codes.Unavailable,
			wantAttempts: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &testService{emptyCall: tt.emptyCall}
			c := dialTest(t, "passthrough:///"+startServer(t, svc), Config{}, tt.opts...)

			err := call(t.Context(), c)
			assert.Equal(t, tt.wantCode, status.Code(err))
			assert.Equal(t, tt.wantAttempts, svc.attempts.Load())
		})
	}
}

func TestDial_ResolverServiceConfig(t *testing.T) {
	svc := &testService{emptyCall: func(context.Context, int32) error {
		return status.Error(codes.Unavailable, "down")
	}}
	addr := startServer(t, svc)
	r := manual.NewBuilderWithScheme("sc")
	r.BuildCallback = func(_ resolver.Target, cc resolver.ClientConn, _ resolver.BuildOptions) {
		r.InitialState(resolver.State{
			Endpoints: []resolver.Endpoint{{Addresses: []resolver.Address{{Addr: addr}}}},
			ServiceConfig: cc.ParseServiceConfig(`{
				"loadBalancingConfig": [{"pick_first": {}}],
				"methodConfig": [{"name": [{}], "retryPolicy": {
					"maxAttempts": 5, "initialBackoff": "0.01s", "maxBackoff": "0.01s",
					"backoffMultiplier": 1, "retryableStatusCodes": ["UNAVAILABLE"]
				}}]
			}`),
		})
	}
	c := dialTest(t, r.Scheme()+":///svc", Config{}, WithDialOptions(grpc.WithResolvers(r)))

	assert.Equal(t, codes.Unavailable, status.Code(call(t.Context(), c)))
	assert.EqualValues(t, defaultMaxAttempts, svc.attempts.Load())
}

func TestDial_Validation(t *testing.T) {
	ca := tlstest.NewCA(t)
	caFile, certFile, _ := ca.Write(t, t.TempDir(), "svc")

	tests := []struct {
		name    string
		target  string
		cfg     Config
		opts    []Option
		wantErr string
	}{
		{
			name:    "odd headers",
			target:  "passthrough:///x",
			opts:    []Option{WithHeaders("a", "b", "c")},
			wantErr: "WithHeaders needs key and value pairs",
		},
		{
			name:    "discovery without discovery",
			target:  "discovery:///svc",
			wantErr: "discovery target needs WithDiscovery",
		},
		{
			name:    "selector without discovery target",
			target:  "passthrough:///x",
			opts:    []Option{WithSelector(discovery.InstanceID("a"))},
			wantErr: "WithSelector needs a discovery:/// target",
		},
		{
			name:    "tls without ca",
			target:  "passthrough:///x",
			cfg:     Config{TLS: TLS{Enabled: true}},
			wantErr: "tls: ca is required",
		},
		{
			name:    "tls cert without key",
			target:  "passthrough:///x",
			cfg:     Config{TLS: TLS{Enabled: true, CA: caFile, Cert: certFile}},
			wantErr: "cert and key must be set together",
		},
		{
			name:    "tls missing ca file",
			target:  "passthrough:///x",
			cfg:     Config{TLS: TLS{Enabled: true, CA: caFile + ".missing"}},
			wantErr: "read CA",
		},
		{
			name:    "negative timeout",
			target:  "passthrough:///x",
			cfg:     Config{Timeout: -time.Second},
			wantErr: "Config.Timeout must not be negative",
		},
		{
			name:    "negative max recv msg size",
			target:  "passthrough:///x",
			cfg:     Config{MaxRecvMsgSize: -1},
			wantErr: "Config.MaxRecvMsgSize must not be negative",
		},
		{
			name:    "server name without tls",
			target:  "passthrough:///x",
			cfg:     Config{TLS: TLS{ServerName: "storage"}},
			wantErr: "Config.TLS.ServerName needs TLS enabled",
		},
		{
			name:    "negative attempts",
			target:  "passthrough:///x",
			opts:    []Option{WithRetry(RetryPolicy{MaxAttempts: -1})},
			wantErr: "retry max attempts must not be negative",
		},
		{
			name:    "negative initial backoff",
			target:  "passthrough:///x",
			opts:    []Option{WithRetry(RetryPolicy{InitialBackoff: -time.Second})},
			wantErr: "retry backoffs must not be negative",
		},
		{
			name:    "negative max backoff",
			target:  "passthrough:///x",
			opts:    []Option{WithRetry(RetryPolicy{MaxBackoff: -time.Second})},
			wantErr: "retry backoffs must not be negative",
		},
		{
			name:    "negative multiplier",
			target:  "passthrough:///x",
			opts:    []Option{WithRetry(RetryPolicy{BackoffMultiplier: -1})},
			wantErr: "retry backoff multiplier must be finite and not negative",
		},
		{
			name:    "infinite multiplier",
			target:  "passthrough:///x",
			opts:    []Option{WithRetry(RetryPolicy{BackoffMultiplier: math.Inf(1)})},
			wantErr: "retry backoff multiplier must be finite and not negative",
		},
		{
			name:    "nan multiplier",
			target:  "passthrough:///x",
			opts:    []Option{WithRetry(RetryPolicy{BackoffMultiplier: math.NaN()})},
			wantErr: "retry backoff multiplier must be finite and not negative",
		},
		{
			name:    "forwarded token without key",
			target:  "passthrough:///x",
			cfg:     Config{TLS: TLS{Enabled: true, CA: caFile}},
			opts:    []Option{WithForwardedToken("")},
			wantErr: "WithForwardedToken needs a key",
		},
		{
			name:    "forwarded token without tls",
			target:  "passthrough:///x",
			opts:    []Option{WithForwardedToken("x-webitel-access")},
			wantErr: "WithForwardedToken needs Config.TLS enabled",
		},
		{
			name:    "forwarded token with egress policy",
			target:  "dns:///x:443",
			cfg:     Config{TLS: TLS{Enabled: true, CA: caFile}},
			opts:    []Option{WithForwardedToken("x-webitel-access"), WithEgressPolicy(egress.Policy{})},
			wantErr: "WithForwardedToken cannot be used with WithEgressPolicy",
		},
		{
			name:    "forwarded token also in forwarded headers",
			target:  "passthrough:///x",
			cfg:     Config{TLS: TLS{Enabled: true, CA: caFile}},
			opts:    []Option{WithForwardedToken("X-Webitel-Access"), WithForwardedHeaders("baggage", "x-webitel-ACCESS")},
			wantErr: "WithForwardedToken key is also in WithForwardedHeaders",
		},
		{
			name:    "upper case discovery without discovery",
			target:  "Discovery:///svc",
			wantErr: "discovery target needs WithDiscovery",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := Dial(tt.target, tt.cfg, tt.opts...)
			if err == nil {
				_ = conn.Close()
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestDial_TLS(t *testing.T) {
	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "storage")

	srv, err := grpcserver.New(grpcserver.Config{
		Addr: "127.0.0.1:0",
		TLS:  grpcserver.TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile, ClientAuth: grpcserver.ClientCertRequire},
	}, grpcserver.WithoutAuth())
	require.NoError(t, err)
	testgrpc.RegisterTestServiceServer(srv, &testService{})
	require.NoError(t, srv.Start(t.Context()))
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })

	endpoint, err := srv.Endpoint()
	require.NoError(t, err)
	u, err := url.Parse(endpoint)
	require.NoError(t, err)

	target := "passthrough:///" + u.Host

	d := newFakeDiscovery()
	d.updates <- []*discovery.ServiceInstance{instance("a", u.Host)}

	tests := []struct {
		name     string
		target   string
		opts     []Option
		tls      TLS
		wantCode codes.Code
		wantMsg  string
	}{
		{
			name:     "mutual tls",
			tls:      TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile, ServerName: "storage"},
			wantCode: codes.OK,
		},
		{
			name:     "server name is the address",
			tls:      TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile},
			wantCode: codes.Unavailable,
			wantMsg:  "x509: cannot validate certificate for 127.0.0.1",
		},
		{
			name:     "server name is the discovery service name",
			target:   "discovery:///storage",
			opts:     []Option{WithDiscovery(d)},
			tls:      TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile},
			wantCode: codes.OK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tgt := target
			if tt.target != "" {
				tgt = tt.target
			}

			c := dialTest(t, tgt, Config{TLS: tt.tls}, tt.opts...)
			err := call(t.Context(), c)
			assert.Equal(t, tt.wantCode, status.Code(err))
			assert.Contains(t, status.Convert(err).Message(), tt.wantMsg)
		})
	}
}

type handshakeRecorder struct {
	credentials.TransportCredentials

	errs chan error
}

func (c handshakeRecorder) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	nc, info, err := c.TransportCredentials.ServerHandshake(conn)
	if err != nil {
		select {
		case c.errs <- err:
		default:
		}
	}

	return nc, info, err
}

func TestDial_TLSWithoutClientCert(t *testing.T) {
	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "storage")
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	require.NoError(t, err)

	creds := handshakeRecorder{
		TransportCredentials: credentials.NewTLS(&tls.Config{
			Certificates: []tls.Certificate{cert},
			ClientCAs:    ca.Pool(),
			ClientAuth:   tls.RequireAndVerifyClientCert,
			MinVersion:   tls.VersionTLS12,
		}),
		errs: make(chan error, 1),
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	s := grpc.NewServer(grpc.Creds(creds))
	testgrpc.RegisterTestServiceServer(s, &testService{})

	go func() { _ = s.Serve(lis) }()

	t.Cleanup(s.Stop)

	c := dialTest(t, "passthrough:///"+lis.Addr().String(),
		Config{TLS: TLS{Enabled: true, CA: caFile, ServerName: "storage"}})

	assert.Equal(t, codes.Unavailable, status.Code(call(t.Context(), c)))

	select {
	case err := <-creds.errs:
		assert.ErrorContains(t, err, "client didn't provide a certificate")
	case <-time.After(5 * time.Second):
		t.Fatal("no server handshake error")
	}
}

type fakeDiscovery struct {
	updates chan []*discovery.ServiceInstance
}

func newFakeDiscovery() *fakeDiscovery {
	return &fakeDiscovery{updates: make(chan []*discovery.ServiceInstance, 8)}
}

func (d *fakeDiscovery) GetService(context.Context, string) ([]*discovery.ServiceInstance, error) {
	return nil, nil
}

func (d *fakeDiscovery) GetWatcher(ctx context.Context, _ string) (discovery.Watcher, error) {
	return &fakeWatcher{updates: d.updates, done: ctx.Done(), stop: make(chan struct{})}, nil
}

type fakeWatcher struct {
	updates chan []*discovery.ServiceInstance
	done    <-chan struct{}
	stop    chan struct{}
	once    sync.Once
}

func (w *fakeWatcher) Next() ([]*discovery.ServiceInstance, error) {
	select {
	case in := <-w.updates:
		return in, nil
	case <-w.stop:
		return nil, context.Canceled
	case <-w.done:
		return nil, context.Canceled
	}
}

func (w *fakeWatcher) Stop() error {
	w.once.Do(func() { close(w.stop) })

	return nil
}

func instance(id, addr string) *discovery.ServiceInstance {
	return &discovery.ServiceInstance{Id: id, Name: "svc", Endpoints: []string{"grpc://" + addr}}
}

func TestDial_Discovery(t *testing.T) {
	a, b := &testService{}, &testService{}

	d := newFakeDiscovery()
	d.updates <- []*discovery.ServiceInstance{instance("a", startServer(t, a)), instance("b", startServer(t, b))}

	c := dialTest(t, "discovery:///svc", Config{}, WithDiscovery(d), WithLogger(logging.New()))

	require.NoError(t, call(t.Context(), c))
	require.Eventually(t, func() bool {
		return call(t.Context(), c) == nil && a.attempts.Load() > 0 && b.attempts.Load() > 0
	}, 5*time.Second, 10*time.Millisecond, "both instances are used")

	t.Run("instance", func(t *testing.T) {
		beforeA, beforeB := a.attempts.Load(), b.attempts.Load()

		for range 10 {
			require.NoError(t, call(discovery.ContextWithInstance(t.Context(), "b"), c))
		}

		assert.Equal(t, beforeA, a.attempts.Load())
		assert.Equal(t, beforeB+10, b.attempts.Load())
	})

	t.Run("gone", func(t *testing.T) {
		beforeA, beforeB := a.attempts.Load(), b.attempts.Load()
		start := time.Now()
		err := call(discovery.ContextWithInstance(t.Context(), "gone"), c)
		assert.Equal(t, codes.Unavailable, status.Code(err))
		assert.Less(t, time.Since(start), 100*time.Millisecond)
		assert.Equal(t, beforeA, a.attempts.Load())
		assert.Equal(t, beforeB, b.attempts.Load())
	})
}

func TestDial_ContextSelectorWithoutDiscovery(t *testing.T) {
	svc := &testService{}
	c := dialTest(t, "passthrough:///"+startServer(t, svc), Config{})

	require.NoError(t, call(discovery.ContextWithInstance(t.Context(), "call_center-1"), c))
	assert.EqualValues(t, 1, svc.attempts.Load())
}

func TestDial_Selector(t *testing.T) {
	a, b := &testService{}, &testService{}

	d := newFakeDiscovery()
	d.updates <- []*discovery.ServiceInstance{instance("a", startServer(t, a)), instance("b", startServer(t, b))}

	c := dialTest(t, "discovery:///svc", Config{}, WithDiscovery(d), WithSelector(discovery.InstanceID("a")))

	for range 10 {
		require.NoError(t, call(t.Context(), c))
	}

	assert.EqualValues(t, 10, a.attempts.Load())
	assert.Zero(t, b.attempts.Load())
}

func TestDial_EmptyInstances(t *testing.T) {
	d := newFakeDiscovery()
	d.updates <- nil

	c := dialTest(t, "discovery:///svc", Config{}, WithDiscovery(d))

	start := time.Now()
	err := call(t.Context(), c)
	assert.Equal(t, codes.Unavailable, status.Code(err))
	assert.Less(t, time.Since(start), time.Second)
}

func TestDial_UserAgent(t *testing.T) {
	var got atomic.Value

	svc := &testService{emptyCall: func(ctx context.Context, _ int32) error {
		md, _ := metadata.FromIncomingContext(ctx)
		got.Store(md.Get("user-agent"))

		return nil
	}}
	c := dialTest(t, "passthrough:///"+startServer(t, svc), Config{}, WithUserAgent("cases/26.02.0"))

	require.NoError(t, call(t.Context(), c))

	agents, _ := got.Load().([]string)
	require.Len(t, agents, 1)
	assert.True(t, strings.HasPrefix(agents[0], "cases/26.02.0"), agents[0])
}

type attemptCounter struct {
	n atomic.Int32
}

func (c *attemptCounter) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}

func (c *attemptCounter) HandleRPC(_ context.Context, s stats.RPCStats) {
	if _, ok := s.(*stats.Begin); ok {
		c.n.Add(1)
	}
}

func (c *attemptCounter) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}

func (c *attemptCounter) HandleConn(context.Context, stats.ConnStats) {}

func egressCall(t *testing.T, opts []Option, callOpts ...grpc.CallOption) (attempts, served int32, err error) {
	t.Helper()

	svc := &testService{}

	var counter attemptCounter

	opts = append(opts, WithDialOptions(grpc.WithStatsHandler(&counter)))
	c := dialTest(t, "passthrough:///"+startServer(t, svc), Config{}, opts...)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, err = c.EmptyCall(ctx, &testgrpc.Empty{}, callOpts...)

	return counter.n.Load(), svc.attempts.Load(), err
}

func TestDial_Egress(t *testing.T) {
	plainDialer := grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer

		return d.DialContext(ctx, "tcp", addr)
	})

	tests := []struct {
		name     string
		opts     []Option
		callOpts []grpc.CallOption
	}{
		{
			name: "loopback denied",
			opts: []Option{WithEgressPolicy(egress.Policy{})},
		},
		{
			name:     "denied with wait for ready",
			opts:     []Option{WithEgressPolicy(egress.Policy{})},
			callOpts: []grpc.CallOption{grpc.WaitForReady(true)},
		},
		{
			name: "after custom dialer",
			opts: []Option{WithEgressPolicy(egress.Policy{}), WithDialOptions(plainDialer)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			attempts, served, err := egressCall(t, tt.opts, tt.callOpts...)

			require.ErrorIs(t, err, egress.ErrDenied)
			assert.Equal(t, codes.Unavailable, errors.Code(err))
			assert.Contains(t, err.Error(), "egress: address not allowed")
			assert.EqualValues(t, 1, attempts, "the call is retried")
			assert.Zero(t, served)
			// The call deadline is 5s: a wait-for-ready call that waits ends there.
			assert.Less(t, time.Since(start), time.Second, "the call waits")
		})
	}
}

func TestDial_EgressAllowed(t *testing.T) {
	allow := egress.Policy{Allow: []string{"127.0.0.0/8"}}

	attempts, served, err := egressCall(t, []Option{WithEgressPolicy(allow)})
	require.NoError(t, err)
	assert.EqualValues(t, 1, attempts)
	assert.EqualValues(t, 1, served)
}

func TestDial_EgressPropagation(t *testing.T) {
	orig := otel.GetTextMapPropagator()

	otel.SetTextMapPropagator(propagation.Baggage{})
	t.Cleanup(func() { otel.SetTextMapPropagator(orig) })

	member, err := baggage.NewMember("webitel.domain.id", "1")
	require.NoError(t, err)
	bag, err := baggage.New(member)
	require.NoError(t, err)

	allow := egress.Policy{Allow: []string{"127.0.0.0/8"}}

	tests := []struct {
		name string
		opts []Option
		want []string
	}{
		{name: "internal", want: []string{"webitel.domain.id=1"}},
		{name: "egress", opts: []Option{WithEgressPolicy(allow)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got metadata.MD

			c := dialTest(t, "passthrough:///"+startServer(t, &testService{
				emptyCall: func(ctx context.Context, _ int32) error {
					got, _ = metadata.FromIncomingContext(ctx)

					return nil
				},
			}), Config{}, tt.opts...)

			require.NoError(t, call(baggage.ContextWithBaggage(t.Context(), bag), c))
			assert.Equal(t, tt.want, got.Get("baggage"))
		})
	}
}

// enabled returns the metrics of names that set turns on. A nil set, which
// means the default metrics, turns on none of them.
func enabled(set *stats.MetricSet, names []string) []string {
	if set == nil {
		return nil
	}

	var out []string

	for _, n := range names {
		if set.Metrics()[n] {
			out = append(out, n)
		}
	}

	return out
}

func TestTelemetry(t *testing.T) {
	tests := []struct {
		name        string
		isDiscovery bool
		egress      bool
		wantMeter   bool
		wantFields  bool
		wantMetrics []string
	}{
		{name: "internal", wantMeter: true, wantFields: true},
		{
			name:        "discovery",
			isDiscovery: true,
			wantMeter:   true,
			wantFields:  true,
			wantMetrics: append([]string{"grpc.client.call.duration"}, discoveryMetrics...),
		},
		{name: "egress", egress: true},
	}
	orig := otel.GetTextMapPropagator()

	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(orig) })

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := telemetry(tt.isDiscovery, tt.egress)
			assert.Equal(t, tt.wantMeter, o.MetricsOptions.MeterProvider != nil)
			assert.Equal(t, tt.wantFields, len(o.TraceOptions.TextMapPropagator.Fields()) > 0)
			assert.NotNil(t, o.TraceOptions.TracerProvider)
			assert.Equal(t, tt.wantMetrics, enabled(o.MetricsOptions.Metrics,
				append([]string{"grpc.client.call.duration"}, discoveryMetrics...)))
		})
	}
}

func recordMetrics(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	orig := otel.GetMeterProvider()

	otel.SetMeterProvider(mp)
	t.Cleanup(func() {
		otel.SetMeterProvider(orig)

		_ = mp.Shutdown(context.Background())
	})

	return reader
}

func selectorMetric[N int64 | float64](t *testing.T, reader *sdkmetric.ManualReader, name string) []metricdata.DataPoint[N] {
	t.Helper()

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &rm))

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}

			switch d := m.Data.(type) {
			case metricdata.Sum[N]:
				return d.DataPoints
			case metricdata.Gauge[N]:
				return d.DataPoints
			}
		}
	}

	return nil
}

func TestDial_SelectorMetrics(t *testing.T) {
	reader := recordMetrics(t)

	d := newFakeDiscovery()
	d.updates <- []*discovery.ServiceInstance{
		instance("a", startServer(t, &testService{})),
		instance("b", startServer(t, &testService{})),
	}

	c := dialTest(t, "discovery:///svc", Config{}, WithDiscovery(d))

	require.NoError(t, call(t.Context(), c))

	err := call(discovery.ContextWithInstance(t.Context(), "gone"), c)
	require.Equal(t, codes.Unavailable, status.Code(err))

	failed := selectorMetric[int64](t, reader, "grpc.lb.selector.failed_picks")
	require.Len(t, failed, 1)
	assert.EqualValues(t, 1, failed[0].Value)

	target, ok := failed[0].Attributes.Value("grpc.target")
	require.True(t, ok)
	assert.Equal(t, "discovery:///svc", target.AsString())

	endpoints := selectorMetric[int64](t, reader, "grpc.lb.selector.endpoints")
	require.Len(t, endpoints, 1)
	assert.EqualValues(t, 2, endpoints[0].Value)

	d.updates <- nil

	require.Eventually(t, func() bool {
		dp := selectorMetric[int64](t, reader, "grpc.lb.selector.endpoints")

		return len(dp) == 1 && dp[0].Value == 0
	}, 5*time.Second, 10*time.Millisecond, "an empty update is recorded")
}

func TestDial_EgressPolicyDisablesMetrics(t *testing.T) {
	const callDuration = "grpc.client.call.duration"

	addr := startServer(t, &testService{})
	allow := egress.Policy{Allow: []string{"127.0.0.0/8"}}

	tests := []struct {
		name     string
		opts     []Option
		recorded bool
	}{
		{name: "without policy", recorded: true},
		{name: "with policy", opts: []Option{WithEgressPolicy(allow)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := recordMetrics(t)
			c := dialTest(t, "passthrough:///"+addr, Config{}, tt.opts...)

			require.NoError(t, call(t.Context(), c))

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(t.Context(), &rm))

			var got bool

			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					got = got || m.Name == callDuration
				}
			}

			assert.Equal(t, tt.recorded, got)
		})
	}
}

func TestDial_AttemptSpanInstance(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	orig := otel.GetTracerProvider()

	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(orig)

		_ = tp.Shutdown(context.Background())
	})

	addr := startServer(t, &testService{})

	d := newFakeDiscovery()
	d.updates <- []*discovery.ServiceInstance{instance("a", addr)}

	c := dialTest(t, "discovery:///svc", Config{}, WithDiscovery(d))
	require.NoError(t, call(t.Context(), c))

	host, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)

	var found bool

	for _, span := range rec.Ended() {
		if !strings.HasPrefix(span.Name(), "Attempt.") {
			continue
		}

		found = true

		got := map[string]attribute.Value{}
		for _, kv := range span.Attributes() {
			got[string(kv.Key)] = kv.Value
		}

		assert.Equal(t, host, got["server.address"].AsString())
		assert.Equal(t, port, strconv.FormatInt(got["server.port"].AsInt64(), 10))
	}

	assert.True(t, found, "attempt span")
}

func TestDial_EgressAllowName(t *testing.T) {
	tests := []struct {
		name    string
		policy  egress.Policy
		wantErr bool
	}{
		{name: "host allowed", policy: egress.Policy{Allow: []string{"localhost"}}},
		{name: "host not allowed", policy: egress.Policy{}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &testService{}
			_, port, err := net.SplitHostPort(startServer(t, svc))
			require.NoError(t, err)

			c := dialTest(t, "localhost:"+port, Config{}, WithEgressPolicy(tt.policy))

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			_, err = c.EmptyCall(ctx, &testgrpc.Empty{})
			if tt.wantErr {
				require.ErrorIs(t, err, egress.ErrDenied)
				assert.Equal(t, codes.Unavailable, errors.Code(err))
				assert.Zero(t, svc.attempts.Load())

				return
			}

			require.NoError(t, err)
			assert.EqualValues(t, 1, svc.attempts.Load())
		})
	}
}

func TestDial_EgressInvalidPolicy(t *testing.T) {
	_, err := Dial("passthrough:///127.0.0.1:1", Config{}, WithEgressPolicy(egress.Policy{Allow: []string{"*.x"}}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "grpcclient:")
	assert.Contains(t, err.Error(), "Policy.Allow")
}

func TestEgressTarget(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   string
	}{
		{name: "dns", target: "dns:///hooks.example:443", want: "passthrough:///hooks.example:443"},
		{name: "dns upper case", target: "DNS:///hooks.example:443", want: "passthrough:///hooks.example:443"},
		{name: "dns opaque", target: "dns:hooks.example:443", want: "passthrough:///hooks.example:443"},
		{name: "passthrough", target: "passthrough:///10.0.0.1:443", want: "passthrough:///10.0.0.1:443"},
		{name: "host and port", target: "hooks.example:443", want: "passthrough:///hooks.example:443"},
		{name: "ipv6 and port", target: "[2001:db8::1]:443", want: "passthrough:///[2001:db8::1]:443"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := egressTarget(tt.target)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDial_EgressTarget(t *testing.T) {
	tests := []struct {
		name   string
		target string
	}{
		{name: "dns with authority", target: "dns://10.0.0.5:9999/hooks.example:443"},
		{name: "dns without port", target: "dns:///hooks.example"},
		{name: "passthrough without port", target: "passthrough:///hooks.example"},
		{name: "passthrough named port", target: "passthrough:///hooks.example:https"},
		{name: "dns named port", target: "dns:///hooks.example:https"},
		{name: "passthrough with authority", target: "passthrough://x/10.0.0.1:443"},
		{name: "unix", target: "unix:///run/svc.sock"},
		{name: "unix relative", target: "unix:svc.sock"},
		{name: "unix abstract", target: "unix-abstract:svc"},
		{name: "xds", target: "xds:///svc"},
		{name: "discovery", target: "discovery:///storage"},
		{name: "host without port", target: "hooks.example"},
		{name: "named port", target: "hooks.example:https"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn, err := Dial(tt.target, Config{},
				WithEgressPolicy(egress.Policy{}), WithDiscovery(newFakeDiscovery()))
			if err == nil {
				_ = conn.Close()
			}

			require.ErrorIs(t, err, egress.ErrDenied)
		})
	}
}

func TestDial_ServiceInterceptors(t *testing.T) {
	var order []string

	mk := func(name string) grpc.UnaryClientInterceptor {
		return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			order = append(order, name)

			return invoker(ctx, method, req, reply, cc, opts...)
		}
	}
	c := dialTest(t, "passthrough:///"+startServer(t, &testService{}), Config{},
		WithUnaryInterceptors(mk("first"), mk("second")))

	require.NoError(t, call(t.Context(), c))
	assert.Equal(t, []string{"first", "second"}, order)
}
