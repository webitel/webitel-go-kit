package transportfx

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	discoveryfx "github.com/webitel/webitel-go-kit/infra/discovery/fx"
	"github.com/webitel/webitel-go-kit/infra/health"
	healthfx "github.com/webitel/webitel-go-kit/infra/health/fx"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
)

const insecureTarget = "passthrough:///"

// startTestServer runs a server with the test service and returns its address.
func startTestServer(t *testing.T) string {
	t.Helper()

	_, addr := start(t,
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
		registerService(&testService{}),
	)

	return addr
}

type fakeWatcher struct {
	instances []*discovery.ServiceInstance
	sent      bool
	stopped   chan struct{}
	once      sync.Once
}

func (w *fakeWatcher) Next() ([]*discovery.ServiceInstance, error) {
	if !w.sent {
		w.sent = true

		return w.instances, nil
	}

	<-w.stopped

	return nil, context.Canceled
}

func (w *fakeWatcher) Stop() error {
	w.once.Do(func() { close(w.stopped) })

	return nil
}

type fakeProvider struct {
	discovery.DiscoveryProvider

	instances []*discovery.ServiceInstance
}

func (p *fakeProvider) GetWatcher(context.Context, string) (discovery.Watcher, error) {
	return &fakeWatcher{instances: p.instances, stopped: make(chan struct{})}, nil
}

func TestConn_ProvidesAndCloses(t *testing.T) {
	target := insecureTarget + startTestServer(t)

	var (
		client testgrpc.TestServiceClient
		conn   *grpc.ClientConn
	)

	app := fxtest.New(t,
		fx.NopLogger,
		Conn(target, grpcclient.Config{}),
		Client(target, testgrpc.NewTestServiceClient),
		fx.Populate(&client),
		fx.Invoke(fx.Annotate(func(c *grpc.ClientConn) { conn = c }, fx.ParamTags(nameTag(target)))),
	)
	app.RequireStart()

	_, err := client.UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
	require.NoError(t, err)

	app.RequireStop()
	assert.Equal(t, connectivity.Shutdown, conn.GetState())
}

func TestConn_Duplicate(t *testing.T) {
	app := fx.New(fx.NopLogger,
		Conn(insecureTarget+"127.0.0.1:1", grpcclient.Config{}),
		Conn(insecureTarget+"127.0.0.1:1", grpcclient.Config{}),
	)

	assert.Error(t, app.Err())
}

func TestConn_TwoClients(t *testing.T) {
	target := insecureTarget + startTestServer(t)

	var (
		test      testgrpc.TestServiceClient
		reconnect testgrpc.ReconnectServiceClient
		conns     []*grpc.ClientConn
	)

	app := fxtest.New(t,
		fx.NopLogger,
		Conn(target, grpcclient.Config{}),
		Client(target, testgrpc.NewTestServiceClient),
		Client(target, testgrpc.NewReconnectServiceClient),
		fx.Populate(&test, &reconnect),
		fx.Invoke(fx.Annotate(func(c *grpc.ClientConn) { conns = append(conns, c) }, fx.ParamTags(nameTag(target)))),
	)
	app.RequireStart()
	t.Cleanup(app.RequireStop)

	assert.NotNil(t, test)
	assert.NotNil(t, reconnect)
	assert.Len(t, conns, 1)
}

func TestConn_DiscoveryFromGraph(t *testing.T) {
	addr := startTestServer(t)
	target := "discovery:///svc"

	var client testgrpc.TestServiceClient

	t.Run("provider in the graph", func(t *testing.T) {
		app := fxtest.New(t,
			fx.NopLogger,
			fx.Provide(fx.Annotate(
				func() *fakeProvider {
					return &fakeProvider{instances: []*discovery.ServiceInstance{{Id: "a", Endpoints: []string{"grpc://" + addr}}}}
				},
				fx.As(new(discovery.DiscoveryProvider)),
			)),
			Conn(target, grpcclient.Config{}),
			Client(target, testgrpc.NewTestServiceClient),
			fx.Populate(&client),
		)
		app.RequireStart()
		t.Cleanup(app.RequireStop)

		_, err := client.UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
		require.NoError(t, err)
	})

	t.Run("no provider", func(t *testing.T) {
		app := fx.New(fx.NopLogger,
			Conn(target, grpcclient.Config{}),
			Client(target, testgrpc.NewTestServiceClient),
			fx.Populate(&client),
		)

		require.Error(t, app.Err())
		assert.Contains(t, app.Err().Error(), "WithDiscovery")
		assert.Contains(t, app.Err().Error(), strconv.Quote(target))
	})
}

// proxy forwards UnaryCall to c.
func proxy(c testgrpc.TestServiceClient) *testService {
	return &testService{
		unaryCall: func(ctx context.Context, req *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
			return c.UnaryCall(ctx, req)
		},
	}
}

func TestConn_ClosesAfterServerStops(t *testing.T) {
	downstream := insecureTarget + startTestServer(t)

	tests := []struct {
		name  string
		order func(server, conns fx.Option) []fx.Option
	}{
		{name: "conns after the server", order: func(s, c fx.Option) []fx.Option { return []fx.Option{s, c} }},
		{name: "conns before the server", order: func(s, c fx.Option) []fx.Option { return []fx.Option{c, s} }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				registry *health.Registry
				s        *grpcserver.Server
			)

			server := Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth())
			conns := fx.Options(
				Conn(downstream, grpcclient.Config{}),
				Client(downstream, testgrpc.NewTestServiceClient),
				fx.Invoke(func(c testgrpc.TestServiceClient, s *grpcserver.Server) {
					testgrpc.RegisterTestServiceServer(s, proxy(c))
				}),
			)

			app := fxtest.New(t, append([]fx.Option{
				fx.NopLogger,
				fx.Supply(discardLogger()),
				healthfx.Module(healthfx.Config{DrainHold: time.Second}),
			}, append(tt.order(server, conns), fx.Populate(&registry, &s))...)...)
			app.RequireStart()

			endpoint, err := s.Endpoint()
			require.NoError(t, err)

			client := dial(t, strings.TrimPrefix(endpoint, "grpc://"))

			_, err = client.UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
			require.NoError(t, err)

			stopped := make(chan error, 1)

			go func() { stopped <- app.Stop(context.Background()) }()

			require.Eventually(t, func() bool { return registry.Snapshot().Draining }, time.Second, 10*time.Millisecond)

			_, err = client.UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
			require.NoError(t, err, "downstream calls must work during the drain")

			select {
			case err := <-stopped:
				require.NoError(t, err)
			case <-time.After(5 * time.Second):
				t.Fatal("application did not stop")
			}
		})
	}
}

func TestConn_WithDiscoveryfxAndServer(t *testing.T) {
	target := "discovery:///storage"

	var cc *grpc.ClientConn

	states := make(chan connectivity.State, 1)

	agent := newAgent(t)
	agent.onDeregister = func() { states <- cc.GetState() }

	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(discardLogger()),
		Server(grpcserver.Config{Addr: "127.0.0.1:0"}, grpcserver.WithoutAuth()),
		Conn(target, grpcclient.Config{}),
		Client(target, testgrpc.NewTestServiceClient),
		fx.Invoke(func(s *grpcserver.Server, c testgrpc.TestServiceClient) {
			testgrpc.RegisterTestServiceServer(s, proxy(c))
		}),
		fx.Invoke(fx.Annotate(func(c *grpc.ClientConn) { cc = c }, fx.ParamTags(nameTag(target)))),
		discoveryfx.Module(discoveryfx.Config{Addr: agent.addr, Name: "im-test-service"}),
	)
	app.RequireStart()
	app.RequireStop()

	select {
	case state := <-states:
		assert.NotEqual(t, connectivity.Shutdown, state, "connection must stay open on deregister")
	case <-time.After(5 * time.Second):
		t.Fatal("instance was not deregistered")
	}

	assert.Equal(t, connectivity.Shutdown, cc.GetState())
}
