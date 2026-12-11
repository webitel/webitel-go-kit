package grpcclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/credentials/tls/certprovider"
	"google.golang.org/grpc/experimental/opentelemetry"
	"google.golang.org/grpc/keepalive"
	grpcotel "google.golang.org/grpc/stats/opentelemetry"

	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/balancer"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/resolver"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlsconfig"
)

// Component is the instrumentation scope of the client logs.
const Component logging.Component = "github.com/webitel/webitel-go-kit/infra/transport/grpcclient"

const (
	defaultMaxAttempts       = 3
	defaultInitialBackoff    = 100 * time.Millisecond
	defaultMaxBackoff        = time.Second
	defaultBackoffMultiplier = 2
)

// Dial creates a client connection to target. The connection connects lazily,
// on the first call. The caller must Close it.
//
// A target with the discovery scheme, "discovery:///storage", needs
// [WithDiscovery].
func Dial(target string, cfg Config, opts ...Option) (*grpc.ClientConn, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	cfg = cfg.withDefaults()

	isDiscovery := targetScheme(target) == resolver.Scheme
	if err := validate(cfg, &o, isDiscovery); err != nil {
		return nil, err
	}

	if o.egress != nil {
		var err error
		if target, err = egressTarget(target); err != nil {
			return nil, err
		}
	}

	var log *logging.Logger
	if o.logger == nil {
		log = logging.New(logging.WithComponent(Component))
	} else {
		log = o.logger.WithComponent(Component)
	}

	var (
		dialOpts []grpc.DialOption
		provider certprovider.Provider
	)

	if cfg.TLS.Enabled {
		var (
			creds credentials.TransportCredentials
			err   error
		)

		provider, creds, err = tlsCredentials(cfg.TLS)
		if err != nil {
			return nil, err
		}

		dialOpts = append(dialOpts, grpc.WithTransportCredentials(creds))
		if cfg.TLS.ServerName != "" {
			dialOpts = append(dialOpts, grpc.WithAuthority(cfg.TLS.ServerName))
		}
	} else {
		dialOpts = append(dialOpts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	}

	kp := keepalive.ClientParameters{Time: time.Minute, Timeout: 20 * time.Second}
	if o.keepalive != nil {
		kp = *o.keepalive
	}

	bo := backoff.DefaultConfig
	bo.MaxDelay = 10 * time.Second
	unary, stream := interceptors(cfg, &o)

	sc, err := serviceConfig(o.retry)
	if err != nil {
		closeProvider(provider)

		return nil, err
	}

	dialOpts = append(dialOpts,
		grpc.WithDefaultServiceConfig(sc),
		grpc.WithDisableServiceConfig(),
		// A zero MinConnectTimeout would mean a zero connection timeout.
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: bo, MinConnectTimeout: 20 * time.Second}),
		grpc.WithKeepaliveParams(kp),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(cfg.MaxRecvMsgSize)),
		grpcotel.DialOption(telemetry(isDiscovery, o.egress != nil)),
		grpc.WithChainUnaryInterceptor(unary...),
		grpc.WithChainStreamInterceptor(stream...),
	)
	if o.userAgent != "" {
		dialOpts = append(dialOpts, grpc.WithUserAgent(o.userAgent))
	}

	if isDiscovery {
		dialOpts = append(dialOpts, grpc.WithResolvers(resolver.NewBuilder(o.discovery, cfg.TLS.Enabled, log, o.selector)))
	}

	if o.tokenSet {
		dialOpts = append(dialOpts, grpc.WithPerRPCCredentials(tokenCredentials{key: o.token}))
	}

	dialOpts = append(dialOpts, o.dialOptions...)
	if o.egress != nil {
		d := net.Dialer{ControlContext: o.egress.Control}

		dialOpts = append(dialOpts,
			grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
				return d.DialContext(ctx, "tcp", addr)
			}),
			grpc.WithNoProxy(),
		)
	}

	conn, err := grpc.NewClient(target, dialOpts...)
	if err != nil {
		closeProvider(provider)

		return nil, fmt.Errorf("grpcclient: %w", err)
	}

	if provider != nil {
		go closeProviderOnShutdown(conn, provider)
	}

	return conn, nil
}

func validate(cfg Config, o *options, isDiscovery bool) error {
	if err := o.validate(); err != nil {
		return err
	}

	if isDiscovery && o.discovery == nil {
		return errors.New("grpcclient: discovery target needs WithDiscovery")
	}

	if o.selector != nil && !isDiscovery {
		return errors.New("grpcclient: WithSelector needs a discovery:/// target")
	}

	if o.tokenSet {
		if err := validateToken(cfg, o); err != nil {
			return err
		}
	}

	if o.retry.MaxAttempts < 0 {
		return errors.New("grpcclient: retry max attempts must not be negative")
	}

	if o.retry.InitialBackoff < 0 || o.retry.MaxBackoff < 0 {
		return errors.New("grpcclient: retry backoffs must not be negative")
	}

	if m := o.retry.BackoffMultiplier; m < 0 || math.IsNaN(m) || math.IsInf(m, 0) {
		return errors.New("grpcclient: retry backoff multiplier must be finite and not negative")
	}

	return cfg.validate()
}

func validateToken(cfg Config, o *options) error {
	switch {
	case o.token == "":
		return errors.New("grpcclient: WithForwardedToken needs a key")
	case !cfg.TLS.Enabled:
		return errors.New("grpcclient: WithForwardedToken needs Config.TLS enabled")
	case o.egress != nil:
		return errors.New("grpcclient: WithForwardedToken cannot be used with WithEgressPolicy")
	case slices.Contains(forwardKeys(o.forwarded), o.token):
		return errors.New("grpcclient: WithForwardedToken key is also in WithForwardedHeaders")
	}

	return nil
}

// targetScheme returns the scheme of target as gRPC parses it, lowercased.
func targetScheme(target string) string {
	u, err := url.Parse(target)
	if err != nil {
		return ""
	}

	return u.Scheme
}

// egressTarget returns target for a connection with an egress policy. A dns or
// passthrough target without an authority is kept, and a bare host:port gets
// the dns scheme. Any other target fails with an error wrapping
// [egress.ErrDenied]: its resolver would connect past the policy, as the dns
// resolver does to the name server of an authority.
func egressTarget(target string) (string, error) {
	if u, err := url.Parse(target); err == nil && (u.Scheme == "dns" || u.Scheme == "passthrough") {
		if u.Host != "" {
			return "", fmt.Errorf("grpcclient: %w: target %q has an authority", egress.ErrDenied, target)
		}

		return target, nil
	}

	if _, port, err := net.SplitHostPort(target); err == nil {
		if _, err := strconv.ParseUint(port, 10, 16); err == nil {
			return "dns:///" + target, nil
		}
	}

	return "", fmt.Errorf("grpcclient: %w: target %q", egress.ErrDenied, target)
}

func tlsCredentials(c TLS) (certprovider.Provider, credentials.TransportCredentials, error) {
	p, err := tlsconfig.NewProvider(tlsconfig.Files{CA: c.CA, Cert: c.Cert, Key: c.Key})
	if err != nil {
		return nil, nil, fmt.Errorf("grpcclient: tls: %w", err)
	}

	creds, err := tlsconfig.ClientCredentials(p, c.Cert != "")
	if err != nil {
		closeProvider(p)

		return nil, nil, fmt.Errorf("grpcclient: tls: %w", err)
	}

	return p, creds, nil
}

func closeProvider(p certprovider.Provider) {
	if p != nil {
		p.Close()
	}
}

// closeProviderOnShutdown closes p when conn is closed.
func closeProviderOnShutdown(conn *grpc.ClientConn, p certprovider.Provider) {
	for s := conn.GetState(); s != connectivity.Shutdown; s = conn.GetState() {
		conn.WaitForStateChange(context.Background(), s)
	}

	p.Close()
}

// discoveryMetrics are the metrics a discovery connection records on top of
// the default ones, off by default: the per-instance connection metrics of
// grpc-go and the selector metrics of the balancer.
var discoveryMetrics = []string{
	balancer.FailedPicksMetric,
	balancer.EndpointsMetric,
	"grpc.subchannel.connection_attempts_succeeded",
	"grpc.subchannel.connection_attempts_failed",
	"grpc.subchannel.disconnections",
	"grpc.subchannel.open_connections",
}

// telemetry returns the OpenTelemetry options of a connection. A discovery
// connection also records the discovery metrics. A connection with an
// egress policy records traces only: it sends no trace context or baggage,
// and records no metrics, whose grpc.target would be a tenant host.
func telemetry(isDiscovery, egress bool) grpcotel.Options {
	if egress {
		return grpcotel.Options{TraceOptions: opentelemetry.TraceOptions{
			TracerProvider:    otel.GetTracerProvider(),
			TextMapPropagator: propagation.NewCompositeTextMapPropagator(),
		}}
	}

	o := grpcotel.Options{
		MetricsOptions: grpcotel.MetricsOptions{MeterProvider: otel.GetMeterProvider()},
		TraceOptions: opentelemetry.TraceOptions{
			TracerProvider:    otel.GetTracerProvider(),
			TextMapPropagator: otel.GetTextMapPropagator(),
		},
	}
	if isDiscovery {
		o.MetricsOptions.Metrics = grpcotel.DefaultMetrics().Add(discoveryMetrics...)
	}

	return o
}

// interceptors returns the unary and stream chains, outermost first: error
// conversion, timeout (unary only), forwarded headers, static headers, then
// the interceptors of the service in the order passed.
func interceptors(cfg Config, o *options) ([]grpc.UnaryClientInterceptor, []grpc.StreamClientInterceptor) {
	unary := []grpc.UnaryClientInterceptor{unaryErrors, unaryTimeout(cfg.Timeout)}
	stream := []grpc.StreamClientInterceptor{streamErrors}

	if len(o.forwarded) > 0 {
		unary = append(unary, unaryForward(o.forwarded))
		stream = append(stream, streamForward(o.forwarded))
	}

	if len(o.headers) > 0 {
		unary = append(unary, unaryHeaders(o.headers))
		stream = append(stream, streamHeaders(o.headers))
	}

	return append(unary, o.unary...), append(stream, o.stream...)
}

//nolint:tagliatelle // grpc service config keys are camelCase
type retryPolicyJSON struct {
	MaxAttempts          int      `json:"maxAttempts"`
	InitialBackoff       string   `json:"initialBackoff"`
	MaxBackoff           string   `json:"maxBackoff"`
	BackoffMultiplier    float64  `json:"backoffMultiplier"`
	RetryableStatusCodes []uint32 `json:"retryableStatusCodes"`
}

//nolint:tagliatelle // grpc service config keys are camelCase
type methodConfigJSON struct {
	Name        []struct{}      `json:"name"`
	RetryPolicy retryPolicyJSON `json:"retryPolicy"`
}

//nolint:tagliatelle // grpc service config keys are camelCase
type serviceConfigJSON struct {
	LoadBalancingConfig []map[string]struct{} `json:"loadBalancingConfig"`
	MethodConfig        []methodConfigJSON    `json:"methodConfig,omitempty"`
	RetryThrottling     struct {
		MaxTokens  int     `json:"maxTokens"`
		TokenRatio float64 `json:"tokenRatio"`
	} `json:"retryThrottling"`
}

// serviceConfig returns the service config JSON with the balancer and, unless
// p allows one attempt only, the retry policy of every method. Importing the
// balancer package registers it.
func serviceConfig(p RetryPolicy) (string, error) {
	if p.MaxAttempts == 0 {
		p.MaxAttempts = defaultMaxAttempts
	}

	if p.InitialBackoff == 0 {
		p.InitialBackoff = defaultInitialBackoff
	}

	if p.MaxBackoff == 0 {
		p.MaxBackoff = defaultMaxBackoff
	}

	if p.BackoffMultiplier == 0 {
		p.BackoffMultiplier = defaultBackoffMultiplier
	}

	if len(p.Codes) == 0 {
		p.Codes = []codes.Code{codes.Unavailable}
	}

	var sc serviceConfigJSON

	sc.LoadBalancingConfig = []map[string]struct{}{{balancer.Name: {}}}
	sc.RetryThrottling.MaxTokens = 10
	sc.RetryThrottling.TokenRatio = 0.1

	if p.MaxAttempts > 1 {
		rp := retryPolicyJSON{
			MaxAttempts:       p.MaxAttempts,
			InitialBackoff:    seconds(p.InitialBackoff),
			MaxBackoff:        seconds(p.MaxBackoff),
			BackoffMultiplier: p.BackoffMultiplier,
		}
		for _, c := range p.Codes {
			rp.RetryableStatusCodes = append(rp.RetryableStatusCodes, uint32(c))
		}

		sc.MethodConfig = []methodConfigJSON{{Name: []struct{}{{}}, RetryPolicy: rp}}
	}

	b, err := json.Marshal(sc)
	if err != nil {
		return "", fmt.Errorf("grpcclient: marshal service config: %w", err)
	}

	return string(b), nil
}

func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64) + "s"
}
