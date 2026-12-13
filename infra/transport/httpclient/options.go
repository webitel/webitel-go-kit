package httpclient

import (
	"net"
	"slices"

	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

type Option func(*options)

type options struct {
	egress   *egress.Policy
	internal bool
	logger   *logging.Logger

	userAgent string

	maxResponseBytes    int64
	maxResponseBytesSet bool

	redirects    int
	redirectsSet bool

	sensitiveHeaders []string

	insecureSkipVerify bool
	tlsRenegotiation   bool

	retry *RetryPolicy

	proxy       *ProxyConfig
	proxyLoaded ProxyConfig // proxy with its file, loaded by validate

	resolver *net.Resolver // resolver of the egress dialer, set by tests
}

func WithEgressPolicy(p egress.Policy) Option {
	p.Allow = slices.Clone(p.Allow)
	p.Ports = slices.Clone(p.Ports)

	return func(o *options) { o.egress = &p }
}

func WithInternalTargets() Option {
	return func(o *options) { o.internal = true }
}

func WithLogger(l *logging.Logger) Option {
	return func(o *options) { o.logger = l }
}

func WithUserAgent(ua string) Option {
	return func(o *options) { o.userAgent = ua }
}

func WithMaxResponseBytes(n int64) Option {
	return func(o *options) {
		o.maxResponseBytes = n
		o.maxResponseBytesSet = true
	}
}

func WithRedirects(n int) Option {
	return func(o *options) {
		o.redirects = n
		o.redirectsSet = true
	}
}

func WithSensitiveHeaders(names ...string) Option {
	return func(o *options) { o.sensitiveHeaders = append(o.sensitiveHeaders, names...) }
}

func WithInsecureSkipVerify() Option {
	return func(o *options) { o.insecureSkipVerify = true }
}

func WithTLSRenegotiation() Option {
	return func(o *options) { o.tlsRenegotiation = true }
}
