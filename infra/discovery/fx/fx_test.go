package discoveryfx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/consul/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/health"
	healthfx "github.com/webitel/webitel-go-kit/infra/health/fx"
)

func TestConfigWithDefaults(t *testing.T) {
	tests := []struct {
		name string
		in   Config
		want time.Duration
	}{
		{name: "zero", want: DefaultTimeout},
		{name: "explicit value kept", in: Config{Timeout: time.Second}, want: time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.in.withDefaults().Timeout; got != tt.want {
				t.Errorf("withDefaults().Timeout = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestModule_RequiresName(t *testing.T) {
	agent := newAgent(t)

	app := fx.New(
		fx.NopLogger,
		fx.Supply(discardLogger()),
		Module(Config{Addr: agent.addr}),
	)

	if err := app.Err(); err == nil || !strings.Contains(err.Error(), "service name is required") {
		t.Fatalf("app.Err() = %v, want a missing name error", err)
	}
}

func TestModule_Lifecycle(t *testing.T) {
	agent := newAgent(t)

	cfg := Config{
		Addr:      agent.addr,
		Name:      "im-test-service",
		Version:   "1.2.3",
		Endpoints: []string{"grpc://127.0.0.1:8080"},
		Metadata:  map[string]string{"commit": "abc"},
	}

	var provider discovery.DiscoveryProvider

	app := fxtest.New(t,
		fx.Supply(discardLogger()),
		Module(cfg),
		fx.Populate(&provider),
	)

	if provider == nil {
		t.Fatal("DiscoveryProvider was not provided")
	}

	app.RequireStart()

	regs := agent.registrations()
	if len(regs) != 1 {
		t.Fatalf("registrations = %d, want 1", len(regs))
	}

	wantID := discovery.GenerateInstanceID(cfg.Name)
	if got := regs[0]; got.ID != wantID || got.Name != cfg.Name || !maps.Equal(got.Meta, cfg.Metadata) || got.Address != "127.0.0.1" || got.Port != 8080 {
		t.Errorf("registration = %+v, want ID %q, name %q, meta %v, 127.0.0.1:8080", got, wantID, cfg.Name, cfg.Metadata)
	}

	app.RequireStop()

	if got := agent.deregistrations(); !slices.Contains(got, wantID) {
		t.Errorf("deregistrations = %v, want %q", got, wantID)
	}
}

func TestModule_Readiness(t *testing.T) {
	tests := []struct {
		name   string
		health bool
		want   string
	}{
		// Without a registry the heartbeat always reports pass.
		{name: "without health registry", want: api.HealthPassing},
		// A registry with no checks is not ready.
		{name: "with health registry", health: true, want: api.HealthCritical},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := newAgent(t)

			opts := []fx.Option{
				fx.Supply(discardLogger()),
				Module(Config{Addr: agent.addr, Name: "im-test-service", Endpoints: []string{"grpc://127.0.0.1:8080"}}),
			}

			if tt.health {
				opts = append(opts, healthfx.Module(healthfx.Config{}))
			}

			app := fxtest.New(t, opts...).RequireStart()
			defer app.RequireStop()

			if got := agent.waitTTL(t); got != tt.want {
				t.Errorf("TTL status = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestModule_DeregistersAfterDrain(t *testing.T) {
	tests := []struct {
		name  string
		order func(discovery, shutdown fx.Option) []fx.Option
	}{
		{
			name:  "module before shutdown",
			order: func(d, s fx.Option) []fx.Option { return []fx.Option{d, s} },
		},
		{
			name:  "module after shutdown",
			order: func(d, s fx.Option) []fx.Option { return []fx.Option{s, d} },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := newAgent(t)

			var registry atomic.Pointer[health.Registry]

			agent.onDeregister = func() bool {
				h := registry.Load()

				return h != nil && h.Snapshot().Draining
			}

			opts := []fx.Option{
				fx.Supply(discardLogger()),
				healthfx.Module(healthfx.Config{DrainHold: 50 * time.Millisecond}),
				fx.Invoke(func(h *health.Registry) { registry.Store(h) }),
			}

			opts = append(opts, tt.order(
				Module(Config{Addr: agent.addr, Name: "im-test-service", Endpoints: []string{"grpc://127.0.0.1:8080"}}),
				healthfx.Shutdown(),
			)...)

			fxtest.New(t, opts...).RequireStart().RequireStop()

			drained := agent.drainedOnDeregister()
			if len(drained) == 0 {
				t.Fatal("instance was never deregistered")
			}

			for i, ok := range drained {
				if !ok {
					t.Errorf("deregister call %d ran before the drain", i)
				}
			}
		})
	}
}

func groupEndpoint(fn discovery.Endpoint) fx.Option {
	return fx.Provide(fx.Annotate(
		func() discovery.Endpoint { return fn },
		fx.ResultTags(`group:"discovery.endpoints"`),
	))
}

func TestModule_ID(t *testing.T) {
	agent := newAgent(t)

	app := fxtest.New(t,
		fx.Supply(discardLogger()),
		Module(Config{
			ID:        "call_center-7",
			Addr:      agent.addr,
			Name:      "call_center",
			Endpoints: []string{"grpc://127.0.0.1:8080"},
		}),
	)

	app.RequireStart()

	regs := agent.registrations()
	require.Len(t, regs, 1)
	assert.Equal(t, "call_center-7", regs[0].ID)

	app.RequireStop()

	assert.Contains(t, agent.deregistrations(), "call_center-7")
}

func TestModule_GroupEndpoints(t *testing.T) {
	agent := newAgent(t)

	app := fxtest.New(t,
		fx.Supply(discardLogger()),
		Module(Config{
			Addr:      agent.addr,
			Name:      "im-test-service",
			Endpoints: []string{"http://10.0.0.7:8080"},
		}),
		groupEndpoint(func() (string, error) { return "grpc://10.0.0.7:9000", nil }),
	)

	app.RequireStart()
	defer app.RequireStop()

	regs := agent.registrations()
	require.Len(t, regs, 1)
	require.Contains(t, regs[0].TaggedAddresses, "http")
	require.Contains(t, regs[0].TaggedAddresses, "grpc")
	assert.Equal(t, "http://10.0.0.7:8080", regs[0].TaggedAddresses["http"].Address)
	assert.Equal(t, "grpc://10.0.0.7:9000", regs[0].TaggedAddresses["grpc"].Address)
}

// recordingProvider records the endpoints that reach Register.
type recordingProvider struct {
	discovery.DiscoveryProvider

	mu        sync.Mutex
	endpoints []string
}

func (p *recordingProvider) Register(ctx context.Context, instance *discovery.ServiceInstance) error {
	p.mu.Lock()
	p.endpoints = slices.Clone(instance.Endpoints)
	p.mu.Unlock()

	return p.DiscoveryProvider.Register(ctx, instance)
}

func TestModule_GroupEndpointsAreSorted(t *testing.T) {
	agent := newAgent(t)
	rec := new(recordingProvider)

	app := fxtest.New(t,
		fx.Supply(discardLogger()),
		fx.Decorate(func(p discovery.DiscoveryProvider) discovery.DiscoveryProvider {
			rec.DiscoveryProvider = p

			return rec
		}),
		Module(Config{
			Addr:      agent.addr,
			Name:      "im-test-service",
			Endpoints: []string{"ws://10.0.0.7:7000"},
		}),
		groupEndpoint(func() (string, error) { return "wss://10.0.0.7:7443", nil }),
		groupEndpoint(func() (string, error) { return "http://10.0.0.7:8080", nil }),
		groupEndpoint(func() (string, error) { return "grpc://10.0.0.7:9000", nil }),
		groupEndpoint(func() (string, error) { return "amqp://10.0.0.7:5672", nil }),
	)

	app.RequireStart()
	defer app.RequireStop()

	rec.mu.Lock()
	defer rec.mu.Unlock()

	// The static endpoint stays first; the group follows it, sorted.
	assert.Equal(t, []string{
		"ws://10.0.0.7:7000",
		"amqp://10.0.0.7:5672",
		"grpc://10.0.0.7:9000",
		"http://10.0.0.7:8080",
		"wss://10.0.0.7:7443",
	}, rec.endpoints)
}

func TestModule_SchemeConflict(t *testing.T) {
	tests := []struct {
		name  string
		cfg   []string
		group []string
	}{
		{name: "static and group", cfg: []string{"grpc://10.0.0.1:1"}, group: []string{"grpc://10.0.0.2:2"}},
		{name: "two in group", group: []string{"grpc://10.0.0.1:1", "grpc://10.0.0.2:2"}},
		{name: "two static", cfg: []string{"grpc://10.0.0.1:1", "grpc://10.0.0.2:2"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := newAgent(t)

			opts := []fx.Option{
				fx.NopLogger,
				fx.Supply(discardLogger()),
				Module(Config{Addr: agent.addr, Name: "im-test-service", Endpoints: tt.cfg}),
			}

			for _, u := range tt.group {
				opts = append(opts, groupEndpoint(func() (string, error) { return u, nil }))
			}

			app := fx.New(opts...)
			require.NoError(t, app.Err())

			err := app.Start(context.Background())
			require.Error(t, err)
			assert.ErrorContains(t, err, `"grpc"`)
			assert.ErrorContains(t, err, "10.0.0.1:1")
			assert.ErrorContains(t, err, "10.0.0.2:2")
			assert.Empty(t, agent.registrations())
		})
	}
}

func TestModule_NoEndpoints(t *testing.T) {
	agent := newAgent(t)

	app := fx.New(
		fx.NopLogger,
		fx.Supply(discardLogger()),
		Module(Config{Addr: agent.addr, Name: "im-test-service"}),
	)
	require.NoError(t, app.Err())

	err := app.Start(context.Background())
	require.Error(t, err)
	assert.ErrorContains(t, err, "Config.Endpoints")
	assert.ErrorContains(t, err, "discovery.endpoints")
	assert.Empty(t, agent.registrations())
}

func TestModule_PrimaryAddressFromSortedGroup(t *testing.T) {
	agent := newAgent(t)

	app := fxtest.New(t,
		fx.Supply(discardLogger()),
		Module(Config{Addr: agent.addr, Name: "im-test-service"}),
		groupEndpoint(func() (string, error) { return "http://10.0.0.7:8080", nil }),
		groupEndpoint(func() (string, error) { return "grpc://10.0.0.7:9000", nil }),
	)

	app.RequireStart()
	defer app.RequireStop()

	regs := agent.registrations()
	require.Len(t, regs, 1)
	assert.Equal(t, 9000, regs[0].Port)
}

func TestModule_EndpointError(t *testing.T) {
	agent := newAgent(t)

	app := fx.New(
		fx.NopLogger,
		fx.Supply(discardLogger()),
		Module(Config{Addr: agent.addr, Name: "im-test-service"}),
		groupEndpoint(func() (string, error) { return "", errors.New("no advertise address") }),
	)
	require.NoError(t, app.Err())

	err := app.Start(context.Background())
	require.Error(t, err)
	assert.ErrorContains(t, err, "no advertise address")
	assert.Empty(t, agent.registrations())
}

func TestModule_RegistersAfterGroupConstructor(t *testing.T) {
	tests := []struct {
		name  string
		order func(module, group fx.Option) []fx.Option
	}{
		{name: "module first", order: func(m, g fx.Option) []fx.Option { return []fx.Option{m, g} }},
		{name: "module last", order: func(m, g fx.Option) []fx.Option { return []fx.Option{g, m} }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agent := newAgent(t)

			var (
				mu     sync.Mutex
				events []string
			)

			record := func(e string) {
				mu.Lock()
				defer mu.Unlock()

				events = append(events, e)
			}

			agent.onRegister = func() { record("register") }
			// The provider may call the agent more than once per Deregister,
			// so every call is recorded and consecutive repeats are compacted.
			agent.onDeregister = func() bool {
				record("deregister")

				return false
			}

			group := fx.Provide(fx.Annotate(
				func(lc fx.Lifecycle) discovery.Endpoint {
					lc.Append(fx.Hook{
						OnStart: func(context.Context) error { record("listen"); return nil },
						OnStop:  func(context.Context) error { record("stop"); return nil },
					})

					return func() (string, error) { return "grpc://10.0.0.7:9000", nil }
				},
				fx.ResultTags(`group:"discovery.endpoints"`),
			))

			module := Module(Config{Addr: agent.addr, Name: "im-test-service"})

			opts := append([]fx.Option{fx.Supply(discardLogger())}, tt.order(module, group)...)
			fxtest.New(t, opts...).RequireStart().RequireStop()

			mu.Lock()
			defer mu.Unlock()

			assert.Equal(t, []string{"listen", "register", "deregister", "stop"}, slices.Compact(events))
		})
	}
}

// fakeAgent serves the Consul agent endpoints the provider calls.
type fakeAgent struct {
	addr         string
	onRegister   func()
	onDeregister func() bool

	mu      sync.Mutex
	regs    []api.AgentServiceRegistration
	ttl     []string
	dereg   []string
	drained []bool
}

func newAgent(t *testing.T) *fakeAgent {
	t.Helper()

	a := new(fakeAgent)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/self", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Config":{"NodeName":"test-node"}}`)
	})
	mux.HandleFunc("PUT /v1/agent/service/register", func(_ http.ResponseWriter, r *http.Request) {
		var reg api.AgentServiceRegistration
		if err := json.NewDecoder(r.Body).Decode(&reg); err != nil {
			t.Errorf("decode registration: %v", err)
		}

		a.mu.Lock()
		a.regs = append(a.regs, reg)
		a.mu.Unlock()

		if a.onRegister != nil {
			a.onRegister()
		}
	})
	mux.HandleFunc("PUT /v1/agent/check/update/", func(_ http.ResponseWriter, r *http.Request) {
		var upd struct{ Status string }
		if err := json.NewDecoder(r.Body).Decode(&upd); err != nil {
			t.Errorf("decode ttl update: %v", err)
		}

		a.mu.Lock()
		a.ttl = append(a.ttl, upd.Status)
		a.mu.Unlock()
	})
	mux.HandleFunc("PUT /v1/agent/service/deregister/{id}", func(_ http.ResponseWriter, r *http.Request) {
		drained := a.onDeregister != nil && a.onDeregister()

		a.mu.Lock()
		a.dereg = append(a.dereg, r.PathValue("id"))
		a.drained = append(a.drained, drained)
		a.mu.Unlock()
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	a.addr = strings.TrimPrefix(srv.URL, "http://")

	return a
}

func (a *fakeAgent) registrations() []api.AgentServiceRegistration {
	a.mu.Lock()
	defer a.mu.Unlock()

	return slices.Clone(a.regs)
}

func (a *fakeAgent) deregistrations() []string {
	a.mu.Lock()
	defer a.mu.Unlock()

	return slices.Clone(a.dereg)
}

func (a *fakeAgent) drainedOnDeregister() []bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	return slices.Clone(a.drained)
}

// waitTTL returns the status of the first TTL update.
func (a *fakeAgent) waitTTL(t *testing.T) string {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)

	for {
		a.mu.Lock()
		if len(a.ttl) > 0 {
			status := a.ttl[0]
			a.mu.Unlock()

			return status
		}
		a.mu.Unlock()

		if time.Now().After(deadline) {
			t.Fatal("no TTL update reached the agent")
		}

		time.Sleep(10 * time.Millisecond)
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
