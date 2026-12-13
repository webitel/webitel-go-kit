package grpcclient

import (
	"errors"
	"slices"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

type Option func(*options)

type options struct {
	discovery      discovery.Discovery
	logger         *logging.Logger
	userAgent      string
	forwarded      []string
	headers        []string
	retry          RetryPolicy
	keepalive      *keepalive.ClientParameters
	unary          []grpc.UnaryClientInterceptor
	stream         []grpc.StreamClientInterceptor
	egress         *egress.Policy
	selector       discovery.Selector
	dialOptions    []grpc.DialOption
	headersInvalid bool
	token          string
	tokenSet       bool
}

func (o *options) validate() error {
	if o.headersInvalid {
		return errors.New("grpcclient: WithHeaders needs key and value pairs")
	}

	return nil
}

// WithDiscovery resolves discovery:/// targets through d.
func WithDiscovery(d discovery.Discovery) Option {
	return func(o *options) { o.discovery = d }
}

func WithLogger(l *logging.Logger) Option {
	return func(o *options) { o.logger = l }
}

// WithUserAgent sets the user agent prefix, such as "name/1.2.3".
func WithUserAgent(ua string) Option {
	return func(o *options) { o.userAgent = ua }
}

// WithForwardedHeaders copies these incoming metadata keys to outgoing calls
// that do not set them.
func WithForwardedHeaders(names ...string) Option {
	return func(o *options) { o.forwarded = append(o.forwarded, names...) }
}

// WithForwardedToken forwards the incoming value of key like
// [WithForwardedHeaders], but only over TLS and never to an egress target.
func WithForwardedToken(key string) Option {
	return func(o *options) {
		o.token = strings.ToLower(key)
		o.tokenSet = true
	}
}

func WithHeaders(kv ...string) Option {
	return func(o *options) {
		if len(kv)%2 != 0 {
			o.headersInvalid = true

			return
		}

		o.headers = append(o.headers, kv...)
	}
}

func WithRetry(p RetryPolicy) Option {
	return func(o *options) { o.retry = p }
}

// WithKeepalive replaces the default parameters as a whole.
func WithKeepalive(p keepalive.ClientParameters) Option {
	return func(o *options) { o.keepalive = &p }
}

// WithUnaryInterceptors adds interceptors that run after the ones of the package.
func WithUnaryInterceptors(i ...grpc.UnaryClientInterceptor) Option {
	return func(o *options) { o.unary = append(o.unary, i...) }
}

// WithStreamInterceptors adds interceptors that run after the ones of the package.
func WithStreamInterceptors(i ...grpc.StreamClientInterceptor) Option {
	return func(o *options) { o.stream = append(o.stream, i...) }
}

// WithEgressPolicy applies also over a dialer set with [WithDialOptions].
func WithEgressPolicy(p egress.Policy) Option {
	p.Allow = slices.Clone(p.Allow)
	p.Ports = slices.Clone(p.Ports)

	return func(o *options) { o.egress = &p }
}

func WithSelector(s discovery.Selector) Option {
	return func(o *options) { o.selector = s }
}

// WithDialOptions adds gRPC dial options after the ones of the package.
func WithDialOptions(opts ...grpc.DialOption) Option {
	return func(o *options) { o.dialOptions = append(o.dialOptions, opts...) }
}
