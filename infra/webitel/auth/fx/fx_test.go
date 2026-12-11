package authfx

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"go.uber.org/goleak"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	transportfx "github.com/webitel/webitel-go-kit/infra/transport/fx"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
	"github.com/webitel/webitel-go-kit/infra/webitel/auth"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// fakeDiscovery fails the watcher that gRPC builds on the first RPC. Only
// TestModule_ClosesOnStop makes an RPC, and it expects the closed connection to
// refuse it before that point.
type fakeDiscovery struct{ discovery.DiscoveryProvider }

func (fakeDiscovery) GetWatcher(context.Context, string) (discovery.Watcher, error) {
	return nil, errors.New("fakeDiscovery: no watcher")
}

type fakeAPI map[string]struct {
	ObjClass       string
	WebitelMethods map[string]struct{ Access int }
}

var api = fakeAPI{"Forms": {ObjClass: "forms", WebitelMethods: map[string]struct{ Access int }{"Search": {Access: 1}}}}

func supplyDiscovery() fx.Option {
	return fx.Provide(func() discovery.DiscoveryProvider { return fakeDiscovery{} })
}

func TestModule_Lifecycle(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "defaults"},
		{name: "custom", cfg: Config{Service: "other.app", CacheSize: 5, CallTimeout: time.Second}},
		{name: "cache ttl", cfg: Config{CacheTTL: 30 * time.Second}},
		{name: "cache disabled", cfg: Config{DisableCache: true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fxtest.New(t, supplyDiscovery(), Module(tt.cfg, api)).RequireStart().RequireStop()
		})
	}
}

func TestModule_ProvidesClientAndAuthorizer(t *testing.T) {
	var (
		c *auth.Client
		a *auth.Authorizer
	)

	app := fxtest.New(t, supplyDiscovery(), Module(Config{}, api), fx.Populate(&c, &a))
	defer app.RequireStart().RequireStop()

	if c == nil || a == nil {
		t.Fatalf("client = %v, authorizer = %v, want both provided", c, a)
	}
}

func TestModule_WithoutWebitelAPI(t *testing.T) {
	var c *auth.Client

	app := fxtest.New(t, supplyDiscovery(), Module(Config{}, nil), fx.Populate(&c))
	defer app.RequireStart().RequireStop()

	if c == nil {
		t.Fatal("client was not provided")
	}

	err := fx.ValidateApp(supplyDiscovery(), Module(Config{}, nil), fx.Invoke(func(*auth.Authorizer) {}))
	if err == nil {
		t.Error("an Authorizer must not be provided without a WebitelAPI")
	}
}

func TestModule_RejectsBadAPI(t *testing.T) {
	if err := fx.ValidateApp(supplyDiscovery(), Module(Config{}, "not a map"), fx.Invoke(func(*auth.Authorizer) {})); err != nil {
		t.Fatalf("graph is wired incorrectly: %v", err)
	}

	app := fx.New(fx.NopLogger, supplyDiscovery(), Module(Config{}, "not a map"))
	if app.Err() == nil {
		t.Error("an invalid WebitelAPI must fail at startup")
	}
}

func TestModule_AuthFunc(t *testing.T) {
	t.Run("provided with webitelAPI", func(t *testing.T) {
		var fn grpcserver.AuthFunc

		app := fxtest.New(t, supplyDiscovery(), Module(Config{}, api), fx.Populate(&fn))
		defer app.RequireStart().RequireStop()

		require.NotNil(t, fn)

		// Authorize rejects a call without a method; Client.Authenticate would
		// fail on the missing token instead.
		_, err := fn(t.Context())
		assert.ErrorIs(t, err, auth.ErrMethodUnknown)
	})

	t.Run("not provided without webitelAPI", func(t *testing.T) {
		err := fx.ValidateApp(supplyDiscovery(), Module(Config{}, nil), fx.Invoke(func(grpcserver.AuthFunc) {}))
		assert.ErrorContains(t, err, "missing type: grpcserver.AuthFunc")
	})
}

func TestModule_TransportServer(t *testing.T) {
	app := fxtest.New(t,
		fx.NopLogger,
		supplyDiscovery(),
		Module(Config{}, api),
		transportfx.Server(grpcserver.Config{Addr: "127.0.0.1:0"}),
	)
	require.NoError(t, app.Err())

	app.RequireStart().RequireStop()
}

func TestModule_ClosesOnStop(t *testing.T) {
	var c *auth.Client

	app := fxtest.New(t, supplyDiscovery(), Module(Config{DisableCache: true}, nil), fx.Populate(&c))
	app.RequireStart().RequireStop()

	_, err := c.Session(t.Context(), "t")
	require.ErrorIs(t, err, auth.ErrUnavailable)
	require.NotContains(t, fmt.Sprintf("%v", err), "no watcher", "the call must fail on the closed connection, not on discovery")
}

func TestModule_TLSPassedToDial(t *testing.T) {
	app := fx.New(fx.NopLogger, supplyDiscovery(), Module(Config{TLS: grpcclient.TLS{Enabled: true}}, nil))
	require.ErrorContains(t, app.Err(), "ca is required")
}
