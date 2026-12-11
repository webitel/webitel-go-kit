// Package resolver resolves discovery:///<service> gRPC targets through
// service discovery.
package resolver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/attributes"
	"google.golang.org/grpc/resolver"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/otel/semconv/v0.5.0/grpcconv"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Scheme is the target scheme served by the resolver.
const Scheme = "discovery"

const retryDelay = time.Second

type (
	instanceKey struct{}
	selectorKey struct{}
)

// EndpointWithInstance returns the endpoint with address addr that carries in
// for the balancer.
func EndpointWithInstance(addr string, in *discovery.ServiceInstance) resolver.Endpoint {
	return resolver.Endpoint{
		Addresses:  []resolver.Address{{Addr: addr}},
		Attributes: attributes.New(instanceKey{}, in),
	}
}

// Instance returns the service instance ep belongs to.
func Instance(ep resolver.Endpoint) (*discovery.ServiceInstance, bool) {
	in, ok := ep.Attributes.Value(instanceKey{}).(*discovery.ServiceInstance)

	return in, ok && in != nil
}

// Selector returns the selector the resolver put in the state attributes.
func Selector(attrs *attributes.Attributes) (discovery.Selector, bool) {
	sel, ok := attrs.Value(selectorKey{}).(*discovery.Selector)
	if !ok || sel == nil {
		return nil, false
	}

	return *sel, true
}

type builder struct {
	discovery discovery.Discovery
	tls       bool
	log       *logging.Logger
	selector  discovery.Selector
}

// NewBuilder returns a resolver builder over d. With tls, instances are
// reached on their grpcs endpoint, falling back to grpc; without it, only on
// grpc. A non-nil sel is passed to the balancer in the state attributes.
func NewBuilder(d discovery.Discovery, tls bool, l *logging.Logger, sel discovery.Selector) resolver.Builder {
	return &builder{discovery: d, tls: tls, log: l, selector: sel}
}

func (b *builder) Scheme() string { return Scheme }

func (b *builder) Build(target resolver.Target, cc resolver.ClientConn, _ resolver.BuildOptions) (resolver.Resolver, error) {
	service := target.Endpoint()
	if service == "" {
		return nil, fmt.Errorf("resolver: empty service name in target %q", target.URL.String())
	}

	ctx, cancel := context.WithCancel(context.Background())

	w, err := b.discovery.GetWatcher(ctx, service)
	if err != nil {
		cancel()

		return nil, fmt.Errorf("resolver: watch service %q: %w", service, err)
	}

	r := &discoveryResolver{
		b:       b,
		service: service,
		cc:      cc,
		w:       w,
		cancel:  cancel,
	}
	r.wg.Go(func() { r.watch(ctx) })

	return r, nil
}

type discoveryResolver struct {
	b       *builder
	service string
	cc      resolver.ClientConn
	w       discovery.Watcher
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	once    sync.Once

	// last and recorded belong to the watch goroutine.
	last     []string
	recorded bool
}

func (r *discoveryResolver) watch(ctx context.Context) {
	for {
		instances, err := r.w.Next()
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				return
			}

			r.b.log.WarnCtx(ctx, "discovery watch failed", logging.Str("service", r.service), logging.Err(err))

			select {
			case <-time.After(retryDelay):
				continue
			case <-ctx.Done():
				return
			}
		}

		r.update(ctx, instances)
	}
}

func (r *discoveryResolver) update(ctx context.Context, instances []*discovery.ServiceInstance) {
	var endpoints []resolver.Endpoint

	seen := make(map[string]struct{})

	for _, in := range instances {
		addr, ok := r.b.address(in)
		if !ok {
			if _, secure := endpointHost(in, "grpcs"); secure && !r.b.tls {
				r.b.log.ErrorCtx(ctx, "instance serves only grpcs but the client has no TLS; skipped",
					logging.Str("service", r.service), logging.Str("instance", in.Id))
			}

			continue
		}

		if _, dup := seen[addr]; dup {
			continue
		}

		seen[addr] = struct{}{}
		endpoints = append(endpoints, EndpointWithInstance(addr, in))
	}

	r.record(ctx, seen)

	state := resolver.State{Endpoints: endpoints}
	if r.b.selector != nil {
		state.Attributes = attributes.New(selectorKey{}, &r.b.selector)
	}
	// An empty state makes the balancer return ErrBadResolverState, which is expected here.
	_ = r.cc.UpdateState(state)
}

// record logs the update when it is the first or its address set differs from
// the last recorded one.
func (r *discoveryResolver) record(ctx context.Context, addrs map[string]struct{}) {
	set := slices.Sorted(maps.Keys(addrs))
	if r.recorded && slices.Equal(set, r.last) {
		return
	}

	r.recorded, r.last = true, set

	ev := grpcconv.NewResolverUpdatedEvent(r.service, len(set))
	if len(set) == 0 {
		r.b.log.WarnCtx(ctx, "resolver updated", logging.Ev(ev))

		return
	}

	r.b.log.InfoCtx(ctx, "resolver updated", logging.Ev(ev))
}

// address returns the host:port of in for the builder's TLS mode, preferring
// grpcs when TLS is on.
func (b *builder) address(in *discovery.ServiceInstance) (string, bool) {
	schemes := []string{"grpc"}
	if b.tls {
		schemes = []string{"grpcs", "grpc"}
	}

	for _, scheme := range schemes {
		if host, ok := endpointHost(in, scheme); ok {
			return host, true
		}
	}

	return "", false
}

// endpointHost returns the host:port of the first endpoint of in with the
// given scheme.
func endpointHost(in *discovery.ServiceInstance, scheme string) (string, bool) {
	for _, ep := range in.Endpoints {
		u, err := url.Parse(ep)
		if err == nil && u.Scheme == scheme && u.Host != "" {
			return u.Host, true
		}
	}

	return "", false
}

// ResolveNow does nothing: the watcher pushes updates.
func (r *discoveryResolver) ResolveNow(resolver.ResolveNowOptions) {}

// Close stops the watcher and waits for the watch goroutine.
func (r *discoveryResolver) Close() {
	r.once.Do(func() {
		r.cancel()
		_ = r.w.Stop()
		r.wg.Wait()
	})
}
