package grpcserver

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"buf.build/go/protovalidate"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/authz"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/credentials/tls/certprovider"
	"google.golang.org/grpc/experimental/opentelemetry"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/reflection"
	grpcotel "google.golang.org/grpc/stats/opentelemetry"

	"github.com/webitel/webitel-go-kit/infra/health"
	"github.com/webitel/webitel-go-kit/pkg/hostaddr"
	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver/internal/listener"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlsconfig"

	_ "google.golang.org/grpc/encoding/gzip" // the server decompresses only registered compressors
)

// Component is the instrumentation scope of the server logs.
const Component logging.Component = "github.com/webitel/webitel-go-kit/infra/transport/grpcserver"

// handshakeKeyTimeout bounds the wait for TLS key material in a handshake;
// grpc-go starts server handshakes without a deadline.
const handshakeKeyTimeout = 10 * time.Second

// advertise resolves the address registered in service discovery.
var advertise = hostaddr.Advertise

// Server is a gRPC server with the transport defaults of the kit.
type Server struct {
	cfg  Config
	opts options
	log  *logging.Logger
	srv  *grpc.Server

	// validator checks the requests against their protovalidate rules.
	validator protovalidate.Validator

	// policy checks calls against the policy of WithAuthzPolicy; nil without it.
	policy *authz.StaticInterceptor

	// provider holds the TLS key material while the server runs.
	provider atomic.Pointer[certprovider.Provider]

	mu           sync.Mutex
	started      bool
	stopping     bool
	ln           net.Listener
	advertised   string // "host:port" for service discovery
	advertiseErr error

	done     chan struct{} // closed when Serve returns or Stop runs before Start
	serveErr error         // written before done is closed

	stopDone chan struct{} // closed when the first Stop returns
	stopErr  error         // result of the first Stop; written before stopDone is closed
}

// New validates cfg and loads the TLS files; it opens no listener.
func New(cfg Config, opts ...Option) (*Server, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	if !o.auth.set {
		return nil, errors.New("grpcserver: WithAuth or WithoutAuth is required")
	}

	if !o.auth.off && o.auth.fn == nil {
		return nil, errors.New("grpcserver: WithAuth with nil AuthFunc")
	}

	if err := checkMethods("WithPublicMethods", o.publicMethods); err != nil {
		return nil, err
	}

	if len(o.serviceMethods) > 0 && o.authz == nil {
		return nil, errors.New("grpcserver: WithServiceMethods requires WithAuthzPolicy")
	}

	if err := checkMethods("WithServiceMethods", o.serviceMethods); err != nil {
		return nil, err
	}

	for _, m := range o.serviceMethods {
		if slices.Contains(o.publicMethods, m) {
			return nil, fmt.Errorf("grpcserver: method %q is passed to both WithPublicMethods and WithServiceMethods", m)
		}
	}

	if len(o.serviceMethods) > 0 && (!cfg.TLS.Enabled || cfg.TLS.ClientAuth == ClientCertNone) {
		return nil, errors.New("grpcserver: WithServiceMethods requires TLS with client certificates")
	}

	var policy *authz.StaticInterceptor

	if o.authz != nil {
		var err error
		if policy, err = newAuthz(*o.authz, cfg.TLS, o.serviceMethods); err != nil {
			return nil, err
		}
	}

	validator, err := protovalidate.New()
	if err != nil {
		return nil, fmt.Errorf("grpcserver: protovalidate: %w", err)
	}

	s := &Server{
		cfg:       cfg.withDefaults(),
		opts:      o,
		policy:    policy,
		validator: validator,
		done:      make(chan struct{}),
		stopDone:  make(chan struct{}),
	}
	if o.logger == nil {
		s.log = logging.New(logging.WithComponent(Component))
	} else {
		s.log = o.logger.WithComponent(Component)
	}

	s.srv = grpc.NewServer(s.serverOptions()...)
	if s.cfg.Reflection {
		reflection.Register(s.srv)
	}

	return s, nil
}

// serverOptions returns the gRPC server options in the order they apply.
func (s *Server) serverOptions() []grpc.ServerOption {
	var creds credentials.TransportCredentials
	if s.cfg.TLS.Enabled {
		creds = credentials.NewTLS(&tls.Config{GetConfigForClient: s.configForClient})
	} else {
		creds = insecure.NewCredentials()
	}

	var propagator propagation.TextMapPropagator
	if s.opts.publicEndpoint {
		propagator = propagation.NewCompositeTextMapPropagator()
	} else {
		propagator = otel.GetTextMapPropagator()
	}

	unary, stream := s.interceptors()
	opts := []grpc.ServerOption{
		grpc.Creds(creds),
		// The telemetry interceptors go first, so they wrap the chains below.
		grpcotel.ServerOption(grpcotel.Options{
			MetricsOptions: grpcotel.MetricsOptions{
				MeterProvider: otel.GetMeterProvider(),
				MethodAttributeFilter: func(method string) bool {
					return !strings.HasPrefix(method, "/grpc.reflection.")
				},
			},
			TraceOptions: opentelemetry.TraceOptions{
				TracerProvider:    otel.GetTracerProvider(),
				TextMapPropagator: propagator,
			},
		}),
		grpc.ChainUnaryInterceptor(unary...),
		grpc.ChainStreamInterceptor(stream...),
		grpc.MaxRecvMsgSize(s.cfg.MaxRecvMsgSize),
		grpc.MaxSendMsgSize(s.cfg.MaxSendMsgSize),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             10 * time.Second,
			PermitWithoutStream: true,
		}),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    time.Minute,
			Timeout: 20 * time.Second,
		}),
		grpc.WaitForHandlers(true),
	}

	return slices.Concat(opts, s.opts.serverOptions)
}

// interceptors returns the unary and stream chains, outermost first. The
// interceptors of the service run last, in the order passed.
func (s *Server) interceptors() ([]grpc.UnaryServerInterceptor, []grpc.StreamServerInterceptor) {
	unary := []grpc.UnaryServerInterceptor{
		unaryRealIP(s.cfg.TrustedProxies), s.unaryLogging, unaryErrors, unaryRecovery,
	}

	stream := []grpc.StreamServerInterceptor{
		streamRealIP(s.cfg.TrustedProxies), s.streamLogging, streamErrors, streamRecovery,
	}
	if s.policy != nil {
		unaryAuthz, streamAuthz := s.authzInterceptors()
		unary = append(unary, unaryAuthz)
		stream = append(stream, streamAuthz)
	}

	if !s.opts.auth.off {
		authUnary, authStream := s.authInterceptors()
		unary = append(unary, authUnary)
		stream = append(stream, authStream)
	}

	unaryValidation, streamValidation := s.validationInterceptors()
	unary = append(unary, unaryValidation)
	stream = append(stream, streamValidation)
	unary = append(unary, s.opts.unary...)
	stream = append(stream, s.opts.stream...)

	return unary, stream
}

// configForClient returns the TLS configuration for one connection with the
// key material the provider holds at that moment.
func (s *Server) configForClient(hello *tls.ClientHelloInfo) (*tls.Config, error) {
	p := s.provider.Load()
	if p == nil {
		return nil, errors.New("grpcserver: server is not running")
	}

	ctx, cancel := context.WithTimeout(hello.Context(), handshakeKeyTimeout)
	defer cancel()

	return tlsconfig.ServerConfig(ctx, *p, s.cfg.TLS.ClientAuth.tlsType())
}

// RegisterService implements [grpc.ServiceRegistrar]. Call it before Start.
func (s *Server) RegisterService(desc *grpc.ServiceDesc, impl any) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.started {
		panic("grpcserver: RegisterService called after Start")
	}

	s.srv.RegisterService(desc, impl)
}

// Start listens on Addr and serves in the background. It returns once the
// listener is open; Serve errors after that arrive on Done.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch {
	case s.stopping:
		return errors.New("grpcserver: Start called after Stop")
	case s.started:
		return errors.New("grpcserver: Start called twice")
	}

	if s.cfg.TLS.Enabled {
		p, err := tlsconfig.NewProvider(s.cfg.TLS.files())
		if err != nil {
			return fmt.Errorf("grpcserver: %w", err)
		}

		s.provider.Store(&p)
	}

	ln, ok := listener.FromContext(ctx)
	if !ok {
		var err error

		ln, err = (&net.ListenConfig{}).Listen(ctx, "tcp", s.cfg.Addr)
		if err != nil {
			s.closeProvider()

			return fmt.Errorf("grpcserver: listen on %s: %w", s.cfg.Addr, err)
		}
	}

	s.started = true
	s.ln = ln

	s.advertised, s.advertiseErr = s.advertiseAddr(ln)
	if s.opts.health != nil {
		s.opts.health.Critical(health.SystemGRPC, health.ListenerCheck(ln))
	}

	go s.serve(ln)

	fields := []logging.Field{logging.Str("addr", ln.Addr().String())}
	if s.advertiseErr == nil {
		fields = append(fields, logging.Str("endpoint", s.scheme()+s.advertised))
	}

	s.log.InfoCtx(ctx, "grpc server started", fields...)

	if s.advertiseErr == nil && isLoopback(s.advertised) {
		s.log.WarnCtx(ctx, "advertise address is loopback; other hosts cannot reach the server; set Config.Advertise",
			logging.Str("endpoint", s.scheme()+s.advertised))
	}

	return nil
}

// advertiseAddr returns the "host:port" to register in service discovery.
func (s *Server) advertiseAddr(ln net.Listener) (string, error) {
	if s.cfg.Advertise != "" {
		return s.cfg.Advertise, nil
	}

	tcp, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return "", fmt.Errorf("listener address is %s, not TCP", ln.Addr().Network())
	}

	listen := tcp.AddrPort()

	addr, err := advertise(netip.AddrPortFrom(listen.Addr().Unmap(), listen.Port()))
	if err != nil {
		return "", err
	}

	return addr.String(), nil
}

func (s *Server) scheme() string {
	if s.cfg.TLS.Enabled {
		return "grpcs://"
	}

	return "grpc://"
}

// isLoopback reports whether the host of addr is "localhost" or a loopback IP.
func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}

	if strings.EqualFold(host, "localhost") {
		return true
	}

	ip, err := netip.ParseAddr(host)

	return err == nil && ip.IsLoopback()
}

// serve runs Serve and closes the TLS provider once it returns; Serve
// returns only after the handlers have.
func (s *Server) serve(ln net.Listener) {
	defer close(s.done)
	defer s.closeProvider()

	err := s.srv.Serve(ln)
	if err == nil || errors.Is(err, grpc.ErrServerStopped) {
		return
	}

	s.serveErr = err
	s.log.ErrorCtx(context.Background(), "grpc server stopped serving unexpectedly", logging.Err(err))
}

// Endpoint is the advertised URL: "grpcs://host:port" with TLS, else
// "grpc://host:port". It fails before Start and when the advertise address
// cannot be determined.
func (s *Server) Endpoint() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.started {
		return "", errors.New("grpcserver: Endpoint called before Start")
	}

	if s.advertiseErr != nil {
		return "", fmt.Errorf("grpcserver: advertise address for %s: %w; set Config.Advertise", s.ln.Addr(), s.advertiseErr)
	}

	return s.scheme() + s.advertised, nil
}

// Done is closed when the server stops serving; Err tells why.
func (s *Server) Done() <-chan struct{} {
	return s.done
}

// Err returns the error that made Serve return before Stop, or nil.
func (s *Server) Err() error {
	select {
	case <-s.done:
		return s.serveErr
	default:
		return nil
	}
}

// Stop drains in-flight calls with GracefulStop for up to ShutdownTimeout,
// then forces Stop, which waits for the handlers to return; ctx bounds the
// whole wait. When ctx ends first, Stop returns its error and the forced stop
// goes on in the background. It is safe to call more than once: a later call
// waits, within its own ctx, until the server has stopped.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	first, started := !s.stopping, s.started
	s.stopping = true
	s.mu.Unlock()

	if !first {
		return s.waitStopped(ctx)
	}

	defer close(s.stopDone)

	if !started {
		s.srv.Stop()
		close(s.done)

		return nil
	}

	s.stopErr = s.stopGracefully(ctx)

	return s.stopErr
}

// waitStopped waits for the first Stop to return and, if its ctx ended
// before the server stopped, for the server to stop.
func (s *Server) waitStopped(ctx context.Context) error {
	select {
	case <-s.stopDone:
	case <-ctx.Done():
		return ctx.Err()
	}

	if s.stopErr == nil {
		return nil
	}

	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Server) stopGracefully(ctx context.Context) error {
	graceful := make(chan struct{})

	go func() {
		s.srv.GracefulStop()
		close(graceful)
	}()

	timer := time.NewTimer(s.cfg.ShutdownTimeout)
	defer timer.Stop()

	select {
	case <-graceful:
		<-s.done

		return nil
	case <-ctx.Done():
		s.log.WarnCtx(ctx, "stop canceled before graceful stop finished; forcing stop", logging.Err(ctx.Err()))

		go s.srv.Stop()

		return ctx.Err()
	case <-timer.C:
	}

	s.log.WarnCtx(ctx, "graceful stop timed out; forcing stop",
		logging.Dur("shutdown_timeout", s.cfg.ShutdownTimeout))

	forced := make(chan struct{})

	go func() {
		s.srv.Stop()
		close(forced)
	}()

	select {
	case <-forced:
		<-s.done

		return nil
	case <-ctx.Done():
		s.log.ErrorCtx(ctx, "handlers still running after forced stop", logging.Err(ctx.Err()))

		return ctx.Err()
	}
}

// closeProvider closes the TLS provider, if any. It is safe to call more than
// once.
func (s *Server) closeProvider() {
	if p := s.provider.Swap(nil); p != nil {
		(*p).Close()
	}
}
