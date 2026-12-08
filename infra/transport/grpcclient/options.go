package grpcclient

import (
	"errors"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

// Option configures a connection made by [Dial].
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

// WithLogger sets the logger; the default is a logger of the package
// component.
func WithLogger(l *logging.Logger) Option {
	return func(o *options) { o.logger = l }
}

// WithUserAgent sets the user agent prefix, such as "cases/26.02.0".
func WithUserAgent(ua string) Option {
	return func(o *options) { o.userAgent = ua }
}

// WithForwardedHeaders adds incoming metadata keys that are copied to
// outgoing calls.
func WithForwardedHeaders(names ...string) Option {
	return func(o *options) { o.forwarded = append(o.forwarded, names...) }
}

// WithForwardedToken sends the value of key from the incoming metadata with
// every call, as per-RPC credentials that require TLS: gRPC refuses to send
// them over an insecure connection. A value already in the outgoing metadata
// is kept and nothing is added. [Dial] rejects an empty key, a connection
// without [TLS] enabled, [WithEgressPolicy] and a key that is also passed to
// [WithForwardedHeaders].
func WithForwardedToken(key string) Option {
	return func(o *options) {
		o.token = strings.ToLower(key)
		o.tokenSet = true
	}
}

// WithHeaders adds headers sent with every call, as key and value pairs.
func WithHeaders(kv ...string) Option {
	return func(o *options) {
		if len(kv)%2 != 0 {
			o.headersInvalid = true

			return
		}

		o.headers = append(o.headers, kv...)
	}
}

// WithRetry replaces the default [RetryPolicy].
func WithRetry(p RetryPolicy) Option {
	return func(o *options) { o.retry = p }
}

// WithKeepalive replaces the default keepalive parameters: ping after one
// minute of inactivity, 20s ping timeout, no pings without active calls.
func WithKeepalive(p keepalive.ClientParameters) Option {
	return func(o *options) { o.keepalive = &p }
}

// WithUnaryInterceptors adds unary interceptors of the service. They run
// after the ones of the package, in the order passed.
func WithUnaryInterceptors(i ...grpc.UnaryClientInterceptor) Option {
	return func(o *options) { o.unary = append(o.unary, i...) }
}

// WithStreamInterceptors adds stream interceptors of the service. They run
// after the ones of the package, in the order passed.
func WithStreamInterceptors(i ...grpc.StreamClientInterceptor) Option {
	return func(o *options) { o.stream = append(o.stream, i...) }
}

// WithEgressPolicy limits the addresses the connection may reach. It applies
// to every dial, also after [WithDialOptions].
func WithEgressPolicy(p egress.Policy) Option {
	return func(o *options) { o.egress = &p }
}

// WithSelector narrows the instances of a discovery target. [Dial] rejects it
// for any other target.
func WithSelector(s discovery.Selector) Option {
	return func(o *options) { o.selector = s }
}

// WithDialOptions adds gRPC dial options after the ones of the package.
func WithDialOptions(opts ...grpc.DialOption) Option {
	return func(o *options) { o.dialOptions = append(o.dialOptions, opts...) }
}
