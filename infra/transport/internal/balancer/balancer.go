// Package balancer provides the selector_round_robin gRPC load balancer. It
// spreads calls over ready instances with round robin, narrowed by the
// discovery selector of the call context and the one the resolver passes in
// its state.
package balancer

import (
	"errors"
	"math/rand/v2"
	"net"
	"strconv"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/balancer"
	"google.golang.org/grpc/balancer/endpointsharding"
	"google.golang.org/grpc/balancer/pickfirst"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	estats "google.golang.org/grpc/experimental/stats"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/infra/discovery"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	discoveryresolver "github.com/webitel/webitel-go-kit/infra/transport/internal/resolver"
)

// Name is the name the balancer is registered under.
const Name = "selector_round_robin"

// The selector metrics are off by default; the client enables them for
// discovery connections. They carry no per-instance label.
var (
	failedPicksMetric = estats.RegisterInt64Count(estats.MetricDescriptor{
		Name:        "grpc.lb.selector.failed_picks",
		Description: "Number of picks that failed because no instance matches the selectors.",
		Unit:        "{pick}",
		Labels:      []string{"grpc.target"},
		Default:     false,
	})
	endpointsMetric = estats.RegisterInt64Gauge(estats.MetricDescriptor{
		Name:        "grpc.lb.selector.endpoints",
		Description: "Number of endpoints of the last resolver update.",
		Unit:        "{endpoint}",
		Labels:      []string{"grpc.target"},
		Default:     false,
	})
)

// Names of the selector metrics.
const (
	FailedPicksMetric = "grpc.lb.selector.failed_picks"
	EndpointsMetric   = "grpc.lb.selector.endpoints"
)

func init() {
	balancer.Register(builder{})
}

type builder struct{}

func (builder) Name() string { return Name }

func (builder) Build(cc balancer.ClientConn, opts balancer.BuildOptions) balancer.Balancer {
	b := &selectorBalancer{cc: cc, target: opts.Target.String()}
	childBuilder := balancer.Get(pickfirst.Name).Build
	b.Balancer = endpointsharding.NewBalancer(&pickerConn{ClientConn: cc, b: b}, opts, childBuilder, endpointsharding.Options{})

	return b
}

type selectorBalancer struct {
	balancer.Balancer

	cc       balancer.ClientConn
	target   string
	mu       sync.Mutex
	selector discovery.Selector
}

func (b *selectorBalancer) UpdateClientConnState(ccs balancer.ClientConnState) error {
	sel, _ := discoveryresolver.Selector(ccs.ResolverState.Attributes)

	b.mu.Lock()
	b.selector = sel
	b.mu.Unlock()

	b.cc.MetricsRecorder().RecordInt64Gauge(endpointsMetric, int64(len(ccs.ResolverState.Endpoints)), b.target)

	// Enable the health listener in pickfirst children for client side health
	// checks, as round_robin does.
	ccs.ResolverState = pickfirst.EnableHealthListener(ccs.ResolverState)

	return b.Balancer.UpdateClientConnState(ccs)
}

func (b *selectorBalancer) currentSelector() discovery.Selector {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.selector
}

// pickerConn replaces the endpointsharding picker with one that applies the
// selectors.
type pickerConn struct {
	balancer.ClientConn

	b *selectorBalancer
}

func (cc *pickerConn) UpdateState(state balancer.State) {
	children := endpointsharding.ChildStatesFromPicker(state.Picker)
	p := newPicker(children, cc.b.currentSelector())
	p.metrics = cc.MetricsRecorder()
	p.target = cc.b.target

	cc.ClientConn.UpdateState(balancer.State{ConnectivityState: state.ConnectivityState, Picker: p})
}

type child struct {
	instance *discovery.ServiceInstance
	state    connectivity.State
	picker   balancer.Picker
	exitIdle func()
	// attrs name the endpoint on the attempt span.
	attrs []attribute.KeyValue
}

var errNoInstances = errors.New("no instances")

// picker is immutable after newPicker except for the round robin counter.
type picker struct {
	selector discovery.Selector
	// ctxSelectors is set when a child carries a discovery instance: the
	// context selector applies to discovery targets only.
	ctxSelectors bool
	// ready holds the children in the Ready state, all holds every child.
	ready, all []*child
	// readySelected is ready narrowed by selector, for calls without a
	// context selector.
	readySelected []*child
	next          atomic.Uint32

	metrics estats.MetricsRecorder
	target  string
}

func newPicker(states []endpointsharding.ChildState, sel discovery.Selector) *picker {
	p := &picker{selector: sel, metrics: estats.UnimplementedMetricsRecorder{}}

	for _, s := range states {
		in, ok := childInstance(s)
		p.ctxSelectors = p.ctxSelectors || ok
		c := &child{
			instance: in,
			state:    s.State.ConnectivityState,
			picker:   s.State.Picker,
			exitIdle: s.ExitIdle,
			attrs:    endpointAttrs(s.Endpoint),
		}

		p.all = append(p.all, c)
		if c.state == connectivity.Ready {
			p.ready = append(p.ready, c)
		}
	}

	p.readySelected = p.apply(nil, p.ready)
	p.next.Store(rand.Uint32())

	return p
}

// childInstance returns the service instance of the child endpoint and
// whether the discovery resolver set it. An endpoint without one gets an
// instance of its own that no ID or metadata selector matches.
func childInstance(s endpointsharding.ChildState) (*discovery.ServiceInstance, bool) {
	if in, ok := discoveryresolver.Instance(s.Endpoint); ok {
		return in, true
	}

	var addr string
	if len(s.Endpoint.Addresses) > 0 {
		addr = s.Endpoint.Addresses[0].Addr
	}

	return &discovery.ServiceInstance{Endpoints: []string{addr}}, false
}

// endpointAttrs returns server.address and server.port of the first address
// of the endpoint, or nil if it has none or is not host:port.
func endpointAttrs(e resolver.Endpoint) []attribute.KeyValue {
	if len(e.Addresses) == 0 {
		return nil
	}

	host, portStr, err := net.SplitHostPort(e.Addresses[0].Addr)
	if err != nil {
		return nil
	}

	attrs := []attribute.KeyValue{attribute.String("server.address", host)}
	if port, err := strconv.Atoi(portStr); err == nil {
		attrs = append(attrs, attribute.Int("server.port", port))
	}

	return attrs
}

// apply narrows xs by ctxSel, if not nil, then by the picker selector, if
// set.
func (p *picker) apply(ctxSel discovery.Selector, xs []*child) []*child {
	if ctxSel == nil && p.selector == nil {
		return xs
	}

	byInstance := make(map[*discovery.ServiceInstance]*child, len(xs))

	instances := make([]*discovery.ServiceInstance, len(xs))
	for i, c := range xs {
		byInstance[c.instance] = c
		instances[i] = c.instance
	}

	if ctxSel != nil {
		instances = ctxSel(instances)
	}

	if p.selector != nil {
		instances = p.selector(instances)
	}

	out := make([]*child, 0, len(instances))
	for _, in := range instances {
		if c, ok := byInstance[in]; ok {
			out = append(out, c)
		}
	}

	return out
}

func (p *picker) Pick(info balancer.PickInfo) (balancer.PickResult, error) {
	var ctxSel discovery.Selector
	if p.ctxSelectors {
		ctxSel, _ = discovery.SelectorFromContext(info.Ctx)
	}

	cands := p.readySelected
	if ctxSel != nil {
		cands = p.apply(ctxSel, p.ready)
	}

	if len(cands) > 0 {
		c := cands[p.next.Add(1)%uint32(len(cands))]

		res, err := c.picker.Pick(info)
		if err == nil {
			if span := trace.SpanFromContext(info.Ctx); span.IsRecording() {
				span.SetAttributes(c.attrs...)
			}
		}

		return res, err
	}

	if len(p.all) == 0 {
		// Not a status error, so wait-for-ready calls wait for instances.
		return balancer.PickResult{}, errNoInstances
	}

	known := p.apply(ctxSel, p.all)
	if len(known) == 0 {
		p.metrics.RecordInt64Count(failedPicksMetric, 1, p.target)
		// A status error ends the call without waiting or retries.
		return balancer.PickResult{}, status.Error(codes.Unavailable, "no instance matches the selectors")
	}

	for _, c := range known {
		switch c.state {
		case connectivity.Idle:
			c.exitIdle()

			return balancer.PickResult{}, balancer.ErrNoSubConnAvailable
		case connectivity.Connecting:
			return balancer.PickResult{}, balancer.ErrNoSubConnAvailable
		case connectivity.Ready, connectivity.TransientFailure, connectivity.Shutdown:
			// Look at the next child.
		}
	}
	// The children are in TransientFailure: the picker of one returns its last
	// connection error.
	res, err := known[0].picker.Pick(info)
	if errors.Is(err, egress.ErrDenied) {
		return res, deniedError{err: err}
	}

	return res, err
}

// deniedError is the status error a call ends with when the egress policy
// refuses the address: grpc neither retries it nor waits for ready. It wraps
// the connection error, so errors.Is finds [egress.ErrDenied].
type deniedError struct {
	err error
}

func (e deniedError) Error() string { return e.err.Error() }

func (e deniedError) Unwrap() error { return e.err }

func (e deniedError) GRPCStatus() *status.Status {
	return status.New(codes.Unavailable, e.err.Error())
}
