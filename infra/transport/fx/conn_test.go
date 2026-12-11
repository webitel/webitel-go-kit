package transportfx

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"

	"github.com/webitel/webitel-go-kit/infra/discovery"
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
	})
}
