package grpcserver

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding/gzip"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	rpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/infra/health"
	"github.com/webitel/webitel-go-kit/pkg/hostaddr"
	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type testService struct {
	testgrpc.UnimplementedTestServiceServer

	unaryCall           func(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error)
	streamingOutputCall func(*testgrpc.StreamingOutputCallRequest, grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error
}

func (s *testService) EmptyCall(context.Context, *testgrpc.Empty) (*testgrpc.Empty, error) {
	return &testgrpc.Empty{}, nil
}

func (s *testService) UnaryCall(ctx context.Context, req *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
	if s.unaryCall == nil {
		return &testgrpc.SimpleResponse{}, nil
	}

	return s.unaryCall(ctx, req)
}

func (s *testService) StreamingOutputCall(req *testgrpc.StreamingOutputCallRequest, stream grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
	if s.streamingOutputCall == nil {
		return status.Error(codes.Unimplemented, "no handler")
	}

	return s.streamingOutputCall(req, stream)
}

func startServer(t *testing.T, svc testgrpc.TestServiceServer, cfg Config, opts ...Option) (*Server, *grpc.ClientConn) {
	t.Helper()

	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}

	s, err := New(cfg, append([]Option{WithoutAuth()}, opts...)...)
	require.NoError(t, err)
	testgrpc.RegisterTestServiceServer(s, svc)
	require.NoError(t, s.Start(t.Context()))
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	return s, dial(t, s, insecure.NewCredentials())
}

func dial(t *testing.T, s *Server, creds credentials.TransportCredentials) *grpc.ClientConn {
	t.Helper()

	addr := s.ln.Addr().(*net.TCPAddr)
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(addr.Port))
	conn, err := grpc.NewClient("passthrough:///"+target, grpc.WithTransportCredentials(creds))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

// recordSpans sets the global tracer provider; call it before New reads it.
func recordSpans(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()

	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	origTP, origProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(origTP)
		otel.SetTextMapPropagator(origProp)
		require.NoError(t, tp.Shutdown(context.Background()))
	})

	return exp
}

func serverSpan(t *testing.T, exp *tracetest.InMemoryExporter, method string) tracetest.SpanStub {
	t.Helper()

	var span tracetest.SpanStub

	require.Eventually(t, func() bool {
		for _, s := range exp.GetSpans() {
			if s.Name == "Recv.grpc.testing.TestService."+method {
				span = s

				return true
			}
		}

		return false
	}, 5*time.Second, 10*time.Millisecond)

	return span
}

func recorderLogger(rec *logtest.Recorder) Option {
	return WithLogger(logging.New(logging.WithProvider(rec)))
}

func hasRecord(rec *logtest.Recorder, lvl logging.Level, text string) bool {
	for _, r := range rec.Records() {
		if r.Severity() == lvl.Severity() && strings.Contains(r.Body().AsString(), text) {
			return true
		}
	}

	return false
}

func TestServer_Lifecycle(t *testing.T) {
	s, err := New(Config{Addr: "127.0.0.1:0"}, WithoutAuth())
	require.NoError(t, err)
	testgrpc.RegisterTestServiceServer(s, &testService{})

	_, err = s.Endpoint()
	require.Error(t, err)

	require.NoError(t, s.Start(t.Context()))
	require.Error(t, s.Start(t.Context()))

	endpoint, err := s.Endpoint()
	require.NoError(t, err)

	port := strconv.Itoa(s.ln.Addr().(*net.TCPAddr).Port)
	require.Equal(t, "grpc://127.0.0.1:"+port, endpoint)

	conn := dial(t, s, insecure.NewCredentials())
	_, err = testgrpc.NewTestServiceClient(conn).UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
	require.NoError(t, err)

	require.NoError(t, s.Stop(t.Context()))

	select {
	case <-s.Done():
	default:
		t.Fatal("Done is open after Stop")
	}

	require.NoError(t, s.Err())
	require.NoError(t, s.Stop(t.Context()))
	require.Error(t, s.Start(t.Context()))
}

func TestServer_StopBeforeStart(t *testing.T) {
	s, err := New(Config{Addr: "127.0.0.1:0"}, WithoutAuth())
	require.NoError(t, err)

	require.NoError(t, s.Stop(t.Context()))

	select {
	case <-s.Done():
	default:
		t.Fatal("Done is open after Stop")
	}

	require.NoError(t, s.Err())
	require.Error(t, s.Start(t.Context()))
}

func TestServer_Advertise(t *testing.T) {
	ca := tlstest.NewCA(t)
	_, certFile, keyFile := ca.Write(t, t.TempDir(), "svc")

	fixed := func(ip string) func(netip.AddrPort) (netip.AddrPort, error) {
		return func(listen netip.AddrPort) (netip.AddrPort, error) {
			if !listen.Addr().IsUnspecified() || listen.Addr().Is4In6() {
				return netip.AddrPort{}, net.InvalidAddrError(listen.String())
			}

			return netip.AddrPortFrom(netip.MustParseAddr(ip), listen.Port()), nil
		}
	}
	failing := func(netip.AddrPort) (netip.AddrPort, error) {
		return netip.AddrPort{}, hostaddr.ErrMultiplePrivateIPv4
	}

	tests := []struct {
		name      string
		cfg       Config
		advertise func(netip.AddrPort) (netip.AddrPort, error)
		want      func(port string) string
		wantErr   error
		wantWarn  string
	}{
		{
			name: "configured",
			cfg:  Config{Addr: "127.0.0.1:0", Advertise: "10.1.2.3:9000"},
			want: func(string) string { return "grpc://10.1.2.3:9000" },
		},
		{
			name: "configured with TLS",
			cfg: Config{
				Addr:      "127.0.0.1:0",
				Advertise: "10.1.2.3:9000",
				TLS:       TLS{Enabled: true, Cert: certFile, Key: keyFile},
			},
			want: func(string) string { return "grpcs://10.1.2.3:9000" },
		},
		{
			name:      "unspecified host",
			cfg:       Config{Addr: "0.0.0.0:0"},
			advertise: fixed("10.9.9.9"),
			want:      func(port string) string { return "grpc://10.9.9.9:" + port },
		},
		{
			name:      "undeterminable address",
			cfg:       Config{Addr: "0.0.0.0:0"},
			advertise: failing,
			wantErr:   hostaddr.ErrMultiplePrivateIPv4,
		},
		{
			name:     "loopback",
			cfg:      Config{Addr: "127.0.0.1:0"},
			want:     func(port string) string { return "grpc://127.0.0.1:" + port },
			wantWarn: "loopback",
		},
		{
			name:     "localhost",
			cfg:      Config{Addr: "127.0.0.1:0", Advertise: "localhost:9000"},
			want:     func(string) string { return "grpc://localhost:9000" },
			wantWarn: "loopback",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.advertise != nil {
				orig := advertise
				advertise = tt.advertise

				t.Cleanup(func() { advertise = orig })
			}

			rec := logtest.NewRecorder()

			s, _ := startServer(t, &testService{}, tt.cfg, recorderLogger(rec))

			endpoint, err := s.Endpoint()
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				require.ErrorContains(t, err, "Advertise")

				return
			}

			require.NoError(t, err)

			port := strconv.Itoa(s.ln.Addr().(*net.TCPAddr).Port)
			require.Equal(t, tt.want(port), endpoint)

			if tt.wantWarn != "" {
				require.True(t, hasRecord(rec, logging.LevelWarn, tt.wantWarn), "no Warn record with %q", tt.wantWarn)
			} else {
				require.False(t, hasRecord(rec, logging.LevelWarn, "loopback"))
			}
		})
	}
}

func TestServer_RegisterAfterStart(t *testing.T) {
	s, _ := startServer(t, &testService{}, Config{})

	require.PanicsWithValue(t, "grpcserver: RegisterService called after Start", func() {
		testgrpc.RegisterTestServiceServer(s, &testService{})
	})
}

func TestServer_StopLongStream(t *testing.T) {
	svc := &testService{
		streamingOutputCall: func(_ *testgrpc.StreamingOutputCallRequest, stream grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
			if err := stream.Send(&testgrpc.StreamingOutputCallResponse{}); err != nil {
				return err
			}

			<-stream.Context().Done()

			return stream.Context().Err()
		},
	}
	s, conn := startServer(t, svc, Config{ShutdownTimeout: 100 * time.Millisecond})

	stream, err := testgrpc.NewTestServiceClient(conn).StreamingOutputCall(t.Context(), &testgrpc.StreamingOutputCallRequest{})
	require.NoError(t, err)
	_, err = stream.Recv()
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	start := time.Now()

	require.NoError(t, s.Stop(ctx))

	elapsed := time.Since(start)
	assert.GreaterOrEqual(t, elapsed, 100*time.Millisecond)
	assert.Less(t, elapsed, 2*time.Second)

	_, err = stream.Recv()
	require.Error(t, err)
}

func TestServer_StopHandlerIgnoresContext(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	svc := &testService{
		unaryCall: func(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
			close(started)
			<-release

			return &testgrpc.SimpleResponse{}, nil
		},
	}
	rec := logtest.NewRecorder()
	s, conn := startServer(t, svc, Config{ShutdownTimeout: 50 * time.Millisecond}, recorderLogger(rec))

	callDone := make(chan struct{})

	go func() {
		defer close(callDone)

		_, _ = testgrpc.NewTestServiceClient(conn).UnaryCall(context.Background(), &testgrpc.SimpleRequest{})
	}()

	<-started

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := s.Stop(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), time.Second)
	require.True(t, hasRecord(rec, logging.LevelWarn, "graceful stop timed out; forcing stop"))
	require.True(t, hasRecord(rec, logging.LevelError, "handlers still running after forced stop"))

	close(release)
	<-callDone

	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done is open after the handler returned")
	}

	require.NoError(t, s.Stop(t.Context()))
}

func TestServer_StopCanceledContext(t *testing.T) {
	rec := logtest.NewRecorder()
	s, _ := startServer(t, &testService{}, Config{}, recorderLogger(rec))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, s.Stop(ctx), context.Canceled)
	require.True(t, hasRecord(rec, logging.LevelWarn, "stop canceled before graceful stop finished; forcing stop"))
	require.False(t, hasRecord(rec, logging.LevelError, "handlers still running"))

	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done is open after the forced stop")
	}

	require.NoError(t, s.Stop(t.Context()))
}

func TestServer_StopContextEndsDuringDrain(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	svc := &testService{
		unaryCall: func(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
			close(started)
			<-release

			return &testgrpc.SimpleResponse{}, nil
		},
	}
	rec := logtest.NewRecorder()
	s, conn := startServer(t, svc, Config{ShutdownTimeout: time.Minute}, recorderLogger(rec))

	callDone := make(chan struct{})

	go func() {
		defer close(callDone)

		_, _ = testgrpc.NewTestServiceClient(conn).UnaryCall(context.Background(), &testgrpc.SimpleRequest{})
	}()

	<-started

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()

	require.ErrorIs(t, s.Stop(ctx), context.DeadlineExceeded)
	require.Less(t, time.Since(start), time.Second)
	require.True(t, hasRecord(rec, logging.LevelWarn, "stop canceled before graceful stop finished; forcing stop"))
	require.False(t, hasRecord(rec, logging.LevelError, "handlers still running"))

	// The handler still runs, so a later Stop waits for it within its own ctx.
	ctx2, cancel2 := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel2()

	require.ErrorIs(t, s.Stop(ctx2), context.DeadlineExceeded)

	close(release)
	<-callDone
	require.NoError(t, s.Stop(t.Context()))

	select {
	case <-s.Done():
	default:
		t.Fatal("Done is open after Stop")
	}
}

func TestServer_UnexpectedServeError(t *testing.T) {
	rec := logtest.NewRecorder()
	s, _ := startServer(t, &testService{}, Config{}, recorderLogger(rec))

	require.NoError(t, s.ln.Close())

	select {
	case <-s.Done():
	case <-time.After(time.Second):
		t.Fatal("Done is open after the listener closed")
	}

	require.Error(t, s.Err())
	require.True(t, hasRecord(rec, logging.LevelError, "serv"))
}

func TestServer_TLS(t *testing.T) {
	ca := tlstest.NewCA(t)
	caFile, certFile, keyFile := ca.Write(t, t.TempDir(), "svc")
	s, _ := startServer(t, &testService{}, Config{
		TLS: TLS{Enabled: true, CA: caFile, Cert: certFile, Key: keyFile, ClientAuth: ClientCertRequire},
	})
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	require.NoError(t, err)

	tests := []struct {
		name     string
		config   *tls.Config
		wantCode codes.Code
	}{
		{
			name:     "client certificate",
			config:   &tls.Config{RootCAs: ca.Pool(), Certificates: []tls.Certificate{cert}, ServerName: "svc"},
			wantCode: codes.OK,
		},
		{
			name:     "no client certificate",
			config:   &tls.Config{RootCAs: ca.Pool(), ServerName: "svc"},
			wantCode: codes.Unavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := dial(t, s, credentials.NewTLS(tt.config))
			_, err := testgrpc.NewTestServiceClient(conn).UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
			require.Equal(t, tt.wantCode, status.Code(err), "error: %v", err)
		})
	}
}

func TestServer_MessageSize(t *testing.T) {
	big := &testgrpc.SimpleRequest{Payload: &testgrpc.Payload{Body: make([]byte, 5<<20)}}

	tests := []struct {
		name     string
		cfg      Config
		req      *testgrpc.SimpleRequest
		callOpts []grpc.CallOption
		wantCode codes.Code
	}{
		{
			name:     "over the default limit",
			req:      big,
			wantCode: codes.ResourceExhausted,
		},
		{
			name:     "raised limit",
			cfg:      Config{MaxRecvMsgSize: 8 << 20},
			req:      big,
			wantCode: codes.OK,
		},
		{
			name:     "gzip",
			req:      &testgrpc.SimpleRequest{Payload: &testgrpc.Payload{Body: make([]byte, 1<<20)}},
			callOpts: []grpc.CallOption{grpc.UseCompressor(gzip.Name)},
			wantCode: codes.OK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, conn := startServer(t, &testService{}, tt.cfg)

			_, err := testgrpc.NewTestServiceClient(conn).UnaryCall(t.Context(), tt.req, tt.callOpts...)
			require.Equal(t, tt.wantCode, status.Code(err), "error: %v", err)
		})
	}
}

func TestServer_Reflection(t *testing.T) {
	tests := []struct {
		name       string
		reflection bool
		wantCode   codes.Code
	}{
		{name: "on", reflection: true, wantCode: codes.OK},
		{name: "off", reflection: false, wantCode: codes.Unimplemented},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, conn := startServer(t, &testService{}, Config{Reflection: tt.reflection})

			stream, err := rpb.NewServerReflectionClient(conn).ServerReflectionInfo(t.Context())
			require.NoError(t, err)
			require.NoError(t, stream.Send(&rpb.ServerReflectionRequest{
				MessageRequest: &rpb.ServerReflectionRequest_ListServices{},
			}))
			resp, err := stream.Recv()
			require.Equal(t, tt.wantCode, status.Code(err), "error: %v", err)
			require.NoError(t, stream.CloseSend())

			if tt.wantCode != codes.OK {
				return
			}

			var names []string
			for _, svc := range resp.GetListServicesResponse().GetService() {
				names = append(names, svc.GetName())
			}

			require.Contains(t, names, "grpc.testing.TestService")
		})
	}
}

func TestServer_Health(t *testing.T) {
	reg := health.New(health.DefaultConfig(), slog.New(slog.DiscardHandler))
	require.NoError(t, reg.Start(t.Context()))
	t.Cleanup(func() { require.NoError(t, reg.Stop(context.Background())) })

	startServer(t, &testService{}, Config{}, WithHealth(reg))

	require.Eventually(t, func() bool {
		for _, c := range reg.Snapshot().Checks {
			if c.System == health.SystemGRPC && c.Group == health.GroupCritical {
				return true
			}
		}

		return false
	}, 5*time.Second, 10*time.Millisecond)
}

func TestServer_PublicEndpoint(t *testing.T) {
	const traceID = "0af7651916cd43dd8448eb211c80319c"

	tests := []struct {
		name       string
		opts       []Option
		wantParent bool
	}{
		{name: "internal", wantParent: true},
		{name: "public", opts: []Option{WithPublicEndpoint()}, wantParent: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := recordSpans(t)

			_, conn := startServer(t, &testService{}, Config{}, tt.opts...)

			ctx := metadata.AppendToOutgoingContext(t.Context(), "traceparent", "00-"+traceID+"-b7ad6b7169203331-01")
			_, err := testgrpc.NewTestServiceClient(conn).UnaryCall(ctx, &testgrpc.SimpleRequest{})
			require.NoError(t, err)

			span := serverSpan(t, exp, "UnaryCall")

			if tt.wantParent {
				require.Equal(t, traceID, span.SpanContext.TraceID().String())
				require.True(t, span.Parent.IsValid())
			} else {
				require.NotEqual(t, traceID, span.SpanContext.TraceID().String())
				require.False(t, span.Parent.IsValid())
			}
		})
	}
}

func TestServerAddr(t *testing.T) {
	tests := []struct {
		addr string
		want []attribute.KeyValue
	}{
		{"127.0.0.1:8080", []attribute.KeyValue{semconv.ServerAddress("127.0.0.1"), semconv.ServerPort(8080)}},
		{"[::1]:8080", []attribute.KeyValue{semconv.ServerAddress("::1"), semconv.ServerPort(8080)}},
		{"/tmp/grpc.sock", []attribute.KeyValue{semconv.ServerAddress("/tmp/grpc.sock")}},
		{"bufconn", []attribute.KeyValue{semconv.ServerAddress("bufconn")}},
	}
	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			assert.Equal(t, tt.want, serverAddr(tt.addr))
		})
	}
}
