package transportfx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/consul/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"

	discoveryfx "github.com/webitel/webitel-go-kit/infra/discovery/fx"
	"github.com/webitel/webitel-go-kit/infra/health"
	healthfx "github.com/webitel/webitel-go-kit/infra/health/fx"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func rejectAll(ctx context.Context) (context.Context, error) {
	return ctx, status.Error(codes.Unauthenticated, "rejected")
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
	if s.unaryCall != nil {
		return s.unaryCall(ctx, req)
	}

	return &testgrpc.SimpleResponse{}, nil
}

func (s *testService) StreamingOutputCall(req *testgrpc.StreamingOutputCallRequest, stream grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
	return s.streamingOutputCall(req, stream)
}

func registerService(svc *testService) fx.Option {
	return fx.Invoke(func(s *grpcserver.Server) {
		testgrpc.RegisterTestServiceServer(s, svc)
	})
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func dial(t *testing.T, addr string) testgrpc.TestServiceClient {
	t.Helper()

	conn, err := grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return testgrpc.NewTestServiceClient(conn)
}

// start runs an application with the server and returns its address.
func start(t *testing.T, opts ...fx.Option) (*fxtest.App, string) {
	t.Helper()

	var s *grpcserver.Server

	app := fxtest.New(t, append([]fx.Option{
		fx.NopLogger,
		fx.Populate(&s),
	}, opts...)...)
	app.RequireStart()
	t.Cleanup(app.RequireStop)

	endpoint, err := s.Endpoint()
	require.NoError(t, err)

	return app, strings.TrimPrefix(endpoint, "grpc://")
}

func TestServer_AuthFromGraph(t *testing.T) {
	tests := []struct {
		name string
		opts []fx.Option
		want codes.Code
	}{
		{
			name: "reject all",
			opts: []fx.Option{fx.Supply(grpcserver.AuthFunc(rejectAll)), Server(grpcserver.Config{Addr: "127.0.0.1:0"})},
			want: codes.Unauthenticated,
		},
		{
			name: "WithoutAuth in opts overrides the graph",
			opts: []fx.Option{
				fx.Supply(grpcserver.AuthFunc(rejectAll)),
				Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
			},
			want: codes.OK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, addr := start(t, append(tt.opts, registerService(&testService{}))...)

			_, err := dial(t, addr).EmptyCall(t.Context(), &testgrpc.Empty{})
			assert.Equal(t, tt.want, status.Code(err))
		})
	}

	t.Run("no auth fails the build", func(t *testing.T) {
		app := fx.New(fx.NopLogger, Server(grpcserver.Config{Addr: "127.0.0.1:0"}))

		require.Error(t, app.Err())
		assert.Contains(t, app.Err().Error(), "WithAuth or WithoutAuth")
	})
}

func TestServer_OptionsGroup(t *testing.T) {
	_, addr := start(t,
		fx.Supply(grpcserver.AuthFunc(rejectAll)),
		fx.Provide(fx.Annotate(
			func() grpcserver.Option {
				return grpcserver.WithPublicMethods("/grpc.testing.TestService/UnaryCall")
			},
			fx.ResultTags(`group:"grpcserver.options"`),
		)),
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}),
		registerService(&testService{}),
	)

	client := dial(t, addr)

	_, err := client.UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
	require.NoError(t, err)

	_, err = client.EmptyCall(t.Context(), &testgrpc.Empty{})
	assert.Equal(t, codes.Unauthenticated, status.Code(err))
}

func TestServer_WithoutDiscovery(t *testing.T) {
	_, addr := start(t,
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
		registerService(&testService{}),
	)

	_, err := dial(t, addr).EmptyCall(t.Context(), &testgrpc.Empty{})
	require.NoError(t, err)
}

func TestServer_ShutsDownOnServeError(t *testing.T) {
	var (
		s  *grpcserver.Server
		sd fx.Shutdowner
	)

	app := fxtest.New(t,
		fx.NopLogger,
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
		fx.Populate(&s, &sd),
	)
	app.RequireStart()

	// Stopping the server behind the module's back makes Done close before
	// the application stops.
	require.NoError(t, s.Stop(t.Context()))

	select {
	case sig := <-app.Wait():
		assert.Equal(t, 1, sig.ExitCode)
	case <-time.After(5 * time.Second):
		t.Fatal("application did not shut down")
	}

	app.RequireStop()
}

func TestServer_StartRollbackSkipsDrain(t *testing.T) {
	const drainHold = 2 * time.Second

	errStart := errors.New("start failed")

	app := fx.New(
		fx.NopLogger,
		fx.Supply(discardLogger()),
		healthfx.Module(healthfx.Config{DrainHold: drainHold}),
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
		fx.Invoke(func(lc fx.Lifecycle, _ *grpcserver.Server) {
			lc.Append(fx.Hook{OnStart: func(context.Context) error { return errStart }})
		}),
	)
	require.NoError(t, app.Err())

	// fx rolls back with the start ctx; its deadline is past the drain hold
	// so that a drain shows as time, not as a deadline error.
	ctx, cancel := context.WithTimeout(t.Context(), 5*drainHold)
	defer cancel()

	begin := time.Now()
	err := app.Start(ctx)

	require.ErrorIs(t, err, errStart)
	assert.Less(t, time.Since(begin), drainHold/2, "rollback must not wait for the drain")
}

func TestServer_ServeFailureSkipsDrain(t *testing.T) {
	const drainHold = 2 * time.Second

	var s *grpcserver.Server

	app := fx.New(
		fx.NopLogger,
		fx.Supply(discardLogger()),
		healthfx.Module(healthfx.Config{DrainHold: drainHold}),
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
		fx.Populate(&s),
	)
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(t.Context()))

	// Stopping the server behind the module's back closes Done, as an
	// unexpected Serve error does.
	require.NoError(t, s.Stop(t.Context()))

	select {
	case <-app.Wait():
	case <-time.After(5 * time.Second):
		t.Fatal("application did not request shutdown")
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 5*drainHold)
	defer cancel()

	begin := time.Now()

	require.NoError(t, app.Stop(stopCtx))
	assert.Less(t, time.Since(begin), drainHold/2, "exit after a serve failure must not wait for the drain")
}

func TestServer_StopDrainsWithStartContext(t *testing.T) {
	const drainHold = 200 * time.Millisecond

	app := fx.New(
		fx.NopLogger,
		fx.Supply(discardLogger()),
		healthfx.Module(healthfx.Config{DrainHold: drainHold}),
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
	)

	// context.Background values compare equal, so a stop with the same ctx
	// as the start is not a rollback.
	ctx := context.Background()
	require.NoError(t, app.Start(ctx))

	begin := time.Now()

	require.NoError(t, app.Stop(ctx))
	assert.GreaterOrEqual(t, time.Since(begin), drainHold)
}

func TestServer_StartStopOrder(t *testing.T) {
	tests := []struct {
		name  string
		order func(discovery, rest fx.Option) []fx.Option
	}{
		{name: "discoveryfx first", order: func(d, r fx.Option) []fx.Option { return []fx.Option{d, r} }},
		{name: "discoveryfx last", order: func(d, r fx.Option) []fx.Option { return []fx.Option{r, d} }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				mu     sync.Mutex
				events []string
			)

			record := func(e string) {
				mu.Lock()
				defer mu.Unlock()

				events = append(events, e)
			}

			var (
				registry *health.Registry
				s        *grpcserver.Server
				dialErrs = make(chan error, 8)
				draining = make(chan bool, 8)
				regAddr  = make(chan string, 8)
			)

			agent := newAgent(t)
			agent.onRegister = func(reg api.AgentServiceRegistration) {
				record("register")

				addr := reg.TaggedAddresses["grpc"].Address
				regAddr <- addr

				conn, err := net.DialTimeout("tcp", strings.TrimPrefix(addr, "grpc://"), time.Second)
				if err == nil {
					_ = conn.Close()
				}

				dialErrs <- err
			}
			agent.onDeregister = func() {
				record("deregister")

				draining <- registry.Snapshot().Draining

				endpoint, _ := s.Endpoint()

				conn, err := net.DialTimeout("tcp", strings.TrimPrefix(endpoint, "grpc://"), time.Second)
				if err == nil {
					_ = conn.Close()
				}

				dialErrs <- err
			}

			streaming := make(chan struct{})
			streamDraining := make(chan bool, 1)

			svc := &testService{
				streamingOutputCall: func(_ *testgrpc.StreamingOutputCallRequest, stream grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
					close(streaming)
					<-stream.Context().Done()

					streamDraining <- registry.Snapshot().Draining

					record("handler-exit")

					return nil
				},
			}

			discoveryModule := discoveryfx.Module(discoveryfx.Config{Addr: agent.addr, Name: "im-test-service"})
			rest := fx.Options(
				healthfx.Module(healthfx.Config{DrainHold: 50 * time.Millisecond}),
				Server(grpcserver.Config{Addr: "127.0.0.1:0", ShutdownTimeout: 200 * time.Millisecond}, grpcserver.WithoutAuth()),
				registerService(svc),
			)

			app := fxtest.New(t, append([]fx.Option{
				fx.NopLogger,
				fx.Supply(discardLogger()),
				fx.Populate(&registry, &s),
			}, tt.order(discoveryModule, rest)...)...)
			app.RequireStart()

			endpoint, err := s.Endpoint()
			require.NoError(t, err)
			assert.Equal(t, receive(t, regAddr), endpoint)
			require.NoError(t, receive(t, dialErrs), "server must listen before it is registered")

			// The stream is open when the application stops.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			stream, err := dial(t, strings.TrimPrefix(endpoint, "grpc://")).StreamingOutputCall(ctx, &testgrpc.StreamingOutputCallRequest{})
			require.NoError(t, err)
			receive(t, streaming)

			app.RequireStop()

			assert.False(t, receive(t, draining), "deregister must run before the drain")
			require.NoError(t, receive(t, dialErrs), "server must still answer on deregister")
			assert.True(t, receive(t, streamDraining), "drain must run before the server stops")

			_, err = stream.Recv()
			require.Error(t, err)

			mu.Lock()
			defer mu.Unlock()

			assert.Equal(t, []string{"register", "deregister", "handler-exit"}, events)
		})
	}
}

// receive fails the test if ch yields nothing within five seconds.
func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()

	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("no value received")

		var zero T

		return zero
	}
}

// fakeAgent serves the Consul agent endpoints the provider calls.
type fakeAgent struct {
	addr         string
	onRegister   func(api.AgentServiceRegistration)
	onDeregister func()
}

func newAgent(t *testing.T) *fakeAgent {
	t.Helper()

	a := new(fakeAgent)

	var mu sync.Mutex

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/self", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Config":{"NodeName":"test-node"}}`)
	})
	mux.HandleFunc("PUT /v1/agent/service/register", func(_ http.ResponseWriter, r *http.Request) {
		var reg api.AgentServiceRegistration
		if err := json.NewDecoder(r.Body).Decode(&reg); err != nil {
			t.Errorf("decode registration: %v", err)
		}

		if a.onRegister != nil {
			a.onRegister(reg)
		}
	})
	mux.HandleFunc("PUT /v1/agent/check/update/", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("PUT /v1/agent/service/deregister/{id}", func(http.ResponseWriter, *http.Request) {
		// The provider may call the agent more than once per Deregister;
		// only the first call is reported.
		mu.Lock()
		defer mu.Unlock()

		if a.onDeregister != nil {
			a.onDeregister()
			a.onDeregister = nil
		}
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	a.addr = strings.TrimPrefix(srv.URL, "http://")

	return a
}
