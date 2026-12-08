package balancer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/balancer"
	"google.golang.org/grpc/balancer/endpointsharding"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	testpb "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/resolver/manual"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	discoveryresolver "github.com/webitel/webitel-go-kit/infra/transport/internal/resolver"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

var (
	errConnRefused = errors.New("connection refused")
	errDenied      = fmt.Errorf("dial tcp 10.0.0.5:80: %w: 10.0.0.5:80", egress.ErrDenied)
)

type fakePicker struct {
	id  string
	err error
}

func (p fakePicker) Pick(balancer.PickInfo) (balancer.PickResult, error) {
	if p.err != nil {
		return balancer.PickResult{}, p.err
	}
	return balancer.PickResult{Metadata: metadata.Pairs("instance", p.id)}, nil
}

type testChild struct {
	id       string
	dc       string
	state    connectivity.State
	err      error
	noInst   bool
	exitIdle *atomic.Bool
}

func childStates(children ...testChild) []endpointsharding.ChildState {
	out := make([]endpointsharding.ChildState, 0, len(children))
	for _, c := range children {
		addr := resolver.Address{Addr: c.id + ":1"}
		if !c.noInst {
			addr = discoveryresolver.AddressWithInstance(c.id+":1", &discovery.ServiceInstance{
				Id:       c.id,
				Metadata: map[string]string{"dc": c.dc},
			})
		}
		exitIdle := c.exitIdle
		out = append(out, endpointsharding.ChildState{
			Endpoint: resolver.Endpoint{Addresses: []resolver.Address{addr}},
			State:    balancer.State{ConnectivityState: c.state, Picker: fakePicker{id: c.id, err: c.err}},
			ExitIdle: func() {
				if exitIdle != nil {
					exitIdle.Store(true)
				}
			},
		})
	}
	return out
}

func pick(t *testing.T, ctx context.Context, p balancer.Picker) (string, error) {
	t.Helper()
	res, err := p.Pick(balancer.PickInfo{FullMethodName: "/test.Service/Call", Ctx: ctx})
	if err != nil {
		return "", err
	}
	got := res.Metadata.Get("instance")
	require.Len(t, got, 1)
	return got[0], nil
}

func noSelector(ctx context.Context) context.Context { return ctx }

func withInstance(id string) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		return discovery.ContextWithInstance(ctx, id)
	}
}

func TestPicker_RoundRobin(t *testing.T) {
	p := newPicker(childStates(
		testChild{id: "a", state: connectivity.Ready},
		testChild{id: "b", state: connectivity.Ready},
		testChild{id: "c", state: connectivity.Ready},
	), nil)

	counts := make(map[string]int)
	for range 6 {
		id, err := pick(t, t.Context(), p)
		require.NoError(t, err)
		counts[id]++
	}
	assert.Equal(t, map[string]int{"a": 2, "b": 2, "c": 2}, counts)
}

func TestPicker_Sticky(t *testing.T) {
	tests := []struct {
		name         string
		id           string
		state        connectivity.State
		childErr     error
		want         string
		wantErr      error
		wantCode     codes.Code
		wantMsg      string
		wantExitIdle bool
	}{
		{name: "ready instance", id: "b", state: connectivity.Ready, want: "b"},
		{
			name: "unknown instance", id: "x", state: connectivity.Ready,
			wantCode: codes.Unavailable, wantMsg: "no instance matches the selectors",
		},
		{name: "connecting instance", id: "b", state: connectivity.Connecting, wantErr: balancer.ErrNoSubConnAvailable},
		{
			name: "failed instance", id: "b", state: connectivity.TransientFailure, childErr: errConnRefused,
			wantErr: errConnRefused,
		},
		{
			name: "denied instance", id: "b", state: connectivity.TransientFailure, childErr: errDenied,
			wantErr: egress.ErrDenied, wantCode: codes.Unavailable, wantMsg: errDenied.Error(),
		},
		{name: "idle instance", id: "b", state: connectivity.Idle, wantErr: balancer.ErrNoSubConnAvailable, wantExitIdle: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var exitIdle atomic.Bool
			p := newPicker(childStates(
				testChild{id: "a", state: connectivity.Ready},
				testChild{id: "b", state: tt.state, err: tt.childErr, exitIdle: &exitIdle},
				testChild{id: "c", state: connectivity.Ready},
			), nil)
			ctx := discovery.ContextWithInstance(t.Context(), tt.id)

			for range 3 {
				got, err := pick(t, ctx, p)
				if tt.wantErr != nil {
					require.ErrorIs(t, err, tt.wantErr)
				}
				switch {
				case tt.wantCode != codes.OK:
					require.Equal(t, tt.wantCode, status.Code(err), "error: %v", err)
					assert.Equal(t, tt.wantMsg, status.Convert(err).Message())
				case tt.wantErr != nil:
					_, isStatus := status.FromError(err)
					assert.False(t, isStatus, "a status error drops the call: %v", err)
				default:
					require.NoError(t, err)
					assert.Equal(t, tt.want, got)
				}
			}
			assert.Equal(t, tt.wantExitIdle, exitIdle.Load())
		})
	}
}

func TestPicker_StickyWithPrefer(t *testing.T) {
	p := newPicker(childStates(
		testChild{id: "a", dc: "dc1", state: connectivity.Ready},
		testChild{id: "b", dc: "dc2", state: connectivity.Ready},
	), discovery.Prefer(discovery.Metadata("dc", "dc1")))

	tests := []struct {
		name string
		ctx  func(context.Context) context.Context
		want string
	}{
		{name: "no context selector", ctx: noSelector, want: "a"},
		{name: "context instance", ctx: withInstance("b"), want: "b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tt.ctx(t.Context())
			for range 4 {
				got, err := pick(t, ctx, p)
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
			}
		})
	}
}

func TestPicker_PreferFallsBack(t *testing.T) {
	p := newPicker(childStates(
		testChild{id: "a", dc: "dc1", state: connectivity.TransientFailure},
		testChild{id: "b", dc: "dc2", state: connectivity.Ready},
	), discovery.Prefer(discovery.Metadata("dc", "dc1")))

	for range 4 {
		got, err := pick(t, t.Context(), p)
		require.NoError(t, err)
		assert.Equal(t, "b", got)
	}
}

func TestPicker_NoChildren(t *testing.T) {
	p := newPicker(nil, nil)

	_, err := pick(t, t.Context(), p)
	require.EqualError(t, err, "no instances")
	_, isStatus := status.FromError(err)
	assert.False(t, isStatus, "a status error drops wait-for-ready calls")
}

func TestPicker_WithoutInstances(t *testing.T) {
	p := newPicker(childStates(
		testChild{id: "a", state: connectivity.Ready, noInst: true},
		testChild{id: "b", state: connectivity.Ready, noInst: true},
	), nil)

	tests := []struct {
		name string
		ctx  func(context.Context) context.Context
	}{
		{name: "no context selector", ctx: noSelector},
		{name: "context instance is ignored", ctx: withInstance("a")},
		{
			name: "context selector is ignored",
			ctx: func(ctx context.Context) context.Context {
				return discovery.ContextWithSelector(ctx, discovery.Metadata("dc", "dc1"))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := tt.ctx(t.Context())
			counts := make(map[string]int)
			for range 4 {
				id, err := pick(t, ctx, p)
				require.NoError(t, err)
				counts[id]++
			}
			assert.Equal(t, map[string]int{"a": 2, "b": 2}, counts)
		})
	}
}

type testServer struct {
	testpb.UnimplementedTestServiceServer
	id string
}

func (s *testServer) UnaryCall(context.Context, *testpb.SimpleRequest) (*testpb.SimpleResponse, error) {
	return &testpb.SimpleResponse{Username: s.id}, nil
}

func startServer(t *testing.T, id string) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	testpb.RegisterTestServiceServer(srv, &testServer{id: id})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

type unaryCaller func(ctx context.Context) string

// dial connects to target with the balancer and returns a function making a
// wait-for-ready unary call that reports the server ID.
func dial(t *testing.T, target string, r resolver.Builder) unaryCaller {
	t.Helper()
	conn, err := grpc.NewClient(target,
		grpc.WithResolvers(r),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultServiceConfig(`{"loadBalancingConfig":[{"selector_round_robin":{}}]}`),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := testpb.NewTestServiceClient(conn)

	return func(ctx context.Context) string {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res, err := client.UnaryCall(ctx, &testpb.SimpleRequest{}, grpc.WaitForReady(true))
		require.NoError(t, err)
		return res.GetUsername()
	}
}

// waitReady returns once every instance in ids is ready: a wait-for-ready call
// pinned to an instance waits until that instance connects.
func waitReady(t *testing.T, call unaryCaller, ids ...string) {
	t.Helper()
	for _, id := range ids {
		require.Equal(t, id, call(discovery.ContextWithInstance(t.Context(), id)))
	}
}

func TestBalancer_EndToEnd(t *testing.T) {
	r := manual.NewBuilderWithScheme("balancer-test")
	var endpoints []resolver.Endpoint
	for _, id := range []string{"s1", "s2"} {
		addr := startServer(t, id)
		in := &discovery.ServiceInstance{Id: id, Endpoints: []string{"grpc://" + addr}}
		endpoints = append(endpoints, resolver.Endpoint{
			Addresses: []resolver.Address{discoveryresolver.AddressWithInstance(addr, in)},
		})
	}
	r.InitialState(resolver.State{Endpoints: endpoints})
	call := dial(t, r.Scheme()+":///test", r)
	waitReady(t, call, "s1", "s2")

	prev := call(t.Context())
	for range 4 {
		got := call(t.Context())
		assert.NotEqual(t, prev, got, "consecutive calls go to the same instance")
		prev = got
	}

	ctx := discovery.ContextWithInstance(t.Context(), "s2")
	for range 4 {
		assert.Equal(t, "s2", call(ctx))
	}
}

type fakeWatcher struct {
	instances chan []*discovery.ServiceInstance
	stopped   chan struct{}
	once      sync.Once
}

func (w *fakeWatcher) Next() ([]*discovery.ServiceInstance, error) {
	select {
	case in := <-w.instances:
		return in, nil
	case <-w.stopped:
		return nil, context.Canceled
	}
}

func (w *fakeWatcher) Stop() error {
	w.once.Do(func() { close(w.stopped) })
	return nil
}

type fakeDiscovery struct{ watcher *fakeWatcher }

func (d *fakeDiscovery) GetService(context.Context, string) ([]*discovery.ServiceInstance, error) {
	return nil, errors.New("not used")
}

func (d *fakeDiscovery) GetWatcher(context.Context, string) (discovery.Watcher, error) {
	return d.watcher, nil
}

func TestBalancer_ResolverSelector(t *testing.T) {
	w := &fakeWatcher{
		instances: make(chan []*discovery.ServiceInstance, 1),
		stopped:   make(chan struct{}),
	}
	var instances []*discovery.ServiceInstance
	for id, dc := range map[string]string{"s1": "dc1", "s2": "dc2"} {
		instances = append(instances, &discovery.ServiceInstance{
			Id:        id,
			Metadata:  map[string]string{"dc": dc},
			Endpoints: []string{"grpc://" + startServer(t, id)},
		})
	}
	w.instances <- instances

	r := discoveryresolver.NewBuilder(&fakeDiscovery{watcher: w}, false, logging.New(),
		discovery.Prefer(discovery.Metadata("dc", "dc1")))
	call := dial(t, discoveryresolver.Scheme+":///svc", r)
	waitReady(t, call, "s1", "s2")

	for range 4 {
		assert.Equal(t, "s1", call(t.Context()))
	}
}
