// Package discoveryfx wires service discovery into an fx application: it
// creates the Consul provider, registers the service instance on start and
// deregisters it on stop. With a *health.Registry in the graph the TTL
// heartbeat reports its readiness verdict.
//
//	fx.New(
//		healthfx.Module(healthfx.Config{HTTPAddr: cfg.Health.Addr}),
//		discoveryfx.Module(discoveryfx.Config{
//			Addr:    cfg.Consul.Addr,
//			Name:    model.ServiceName,
//			Version: model.Version,
//		}),
//		// ... servers and dependencies ...
//		healthfx.Shutdown(), // last, so the drain runs before Deregister
//	)
//
// Endpoints of the servers come from the "discovery.endpoints" fx group, so
// Config.Endpoints is only for static URLs. Config.ID is for services that
// keep an instance ID stored elsewhere.
//
// The module provides discovery.DiscoveryProvider.
package discoveryfx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"time"

	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/discovery/consul"
	"github.com/webitel/webitel-go-kit/infra/health"
)

// DefaultTimeout bounds every Consul API call.
const DefaultTimeout = 30 * time.Second

// Config describes the Consul agent and the service instance to register.
// Zero optional fields take their defaults.
type Config struct {
	// ID is the instance ID. Empty means discovery.GenerateInstanceID(Name).
	ID string
	// Addr is the address of the Consul agent.
	Addr string
	// Name is the service name. It is required and also seeds the instance ID.
	Name    string
	Version string
	// Endpoints are static URLs of the service, such as "grpc://10.0.0.1:8080".
	// URLs from the "discovery.endpoints" fx group follow them, sorted. The
	// first one is the address Consul checks, so to pin it, list it here.
	// Two endpoints with the same scheme fail the start.
	Endpoints []string
	Metadata  map[string]string
	// Timeout defaults to DefaultTimeout.
	Timeout time.Duration
}

func (c Config) withDefaults() Config {
	if c.Timeout <= 0 {
		c.Timeout = DefaultTimeout
	}

	return c
}

type params struct {
	fx.In

	Log    *slog.Logger
	Health *health.Registry `optional:"true"`
}

// Module provides discovery.DiscoveryProvider and registers the instance on
// the application's start. It needs a *slog.Logger in the graph. With a
// *health.Registry in the graph the TTL heartbeat reports its readiness;
// without one it always reports pass.
//
// Functions of the "discovery.endpoints" fx group are resolved on start and
// their URLs are sorted and appended to Config.Endpoints. The registration hook is added
// after the constructors of the group, so the services listen before the
// instance is registered.
//
// The instance is deregistered on stop. The hook is added before any root
// level fx.Invoke runs, so healthfx.Shutdown drains the node before it.
func Module(cfg Config) fx.Option {
	cfg = cfg.withDefaults()

	return fx.Module("discovery",
		fx.Provide(func(p params) (discovery.DiscoveryProvider, error) {
			return build(cfg, p)
		}),
		fx.Invoke(func(in registerParams) {
			register(cfg, in)
		}),
	)
}

type registerParams struct {
	fx.In

	Provider  discovery.DiscoveryProvider
	Endpoints []discovery.Endpoint `group:"discovery.endpoints"`
	Lifecycle fx.Lifecycle
}

func register(cfg Config, in registerParams) {
	id := cfg.ID
	if id == "" {
		id = discovery.GenerateInstanceID(cfg.Name)
	}

	var si *discovery.ServiceInstance

	in.Lifecycle.Append(fx.Hook{
		OnStart: func(ctx context.Context) error {
			// fx shuffles the members of a value group on purpose, so the
			// group URLs are sorted to keep the primary address stable.
			resolved := make([]string, 0, len(in.Endpoints))

			for _, resolve := range in.Endpoints {
				endpoint, err := resolve()
				if err != nil {
					return fmt.Errorf("resolve endpoint: %w", err)
				}

				resolved = append(resolved, endpoint)
			}

			slices.Sort(resolved)

			endpoints := append(slices.Clone(cfg.Endpoints), resolved...)

			if err := checkEndpoints(endpoints); err != nil {
				return err
			}

			instance := &discovery.ServiceInstance{
				Id:        id,
				Name:      cfg.Name,
				Version:   cfg.Version,
				Metadata:  cfg.Metadata,
				Endpoints: endpoints,
			}

			if err := in.Provider.Register(ctx, instance); err != nil {
				return fmt.Errorf("register %s in discovery: %w", id, err)
			}

			si = instance

			return nil
		},
		OnStop: func(ctx context.Context) error {
			if si == nil {
				return nil
			}

			if err := in.Provider.Deregister(ctx, si); err != nil {
				return fmt.Errorf("deregister %s from discovery: %w", id, err)
			}

			return nil
		},
	})
}

func checkEndpoints(endpoints []string) error {
	if len(endpoints) == 0 {
		return errors.New("discoveryfx: no endpoints to register: set Config.Endpoints or provide the discovery.endpoints group")
	}

	seen := make(map[string]string, len(endpoints))

	for _, endpoint := range endpoints {
		u, err := url.Parse(endpoint)
		if err != nil {
			return fmt.Errorf("discoveryfx: parse endpoint %q: %w", endpoint, err)
		}

		if prev, ok := seen[u.Scheme]; ok {
			return fmt.Errorf("discoveryfx: endpoints %q and %q share the scheme %q", prev, endpoint, u.Scheme)
		}

		seen[u.Scheme] = endpoint
	}

	return nil
}

func build(cfg Config, p params) (discovery.DiscoveryProvider, error) {
	if cfg.Name == "" {
		return nil, errors.New("discoveryfx: service name is required")
	}

	opts := []discovery.Option[discovery.DiscoveryProvider]{
		discovery.WithHeartbeat[discovery.DiscoveryProvider](true),
		discovery.WithTimeout[discovery.DiscoveryProvider](cfg.Timeout),
	}

	if p.Health != nil {
		opts = append(opts, consul.WithReadiness(p.Health.ReadyFunc()))
	}

	provider, err := discovery.DefaultFactory.CreateProvider(discovery.ProviderConsul, p.Log, cfg.Addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("create discovery provider: %w", err)
	}

	return provider, nil
}
