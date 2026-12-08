package grpcserver

import (
	"context"

	"google.golang.org/grpc"

	"github.com/webitel/webitel-go-kit/infra/health"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Option configures a [Server].
type Option func(*options)

// AuthFunc authenticates a call and returns the context for the handler; the
// shape of go-grpc-middleware's auth.AuthFunc and of auth.Client.Authenticate.
type AuthFunc func(ctx context.Context) (context.Context, error)

type options struct {
	auth           authOption
	publicMethods  []string
	serviceMethods []string
	authz          *AuthzPolicy
	logger         *logging.Logger
	health         *health.Registry
	publicEndpoint bool
	unary          []grpc.UnaryServerInterceptor
	stream         []grpc.StreamServerInterceptor
	serverOptions  []grpc.ServerOption
}

// authOption is the choice made by WithAuth or WithoutAuth; the last one
// passed wins.
type authOption struct {
	set bool     // WithAuth or WithoutAuth was passed
	fn  AuthFunc // nil after WithoutAuth
	off bool     // WithoutAuth was passed last
}

// WithAuth authenticates every call with fn, except the methods passed to
// [WithPublicMethods] and the health and reflection services. [New] requires
// either WithAuth or [WithoutAuth]; the last one passed wins.
func WithAuth(fn AuthFunc) Option {
	return func(o *options) {
		o.auth = authOption{set: true, fn: fn}
	}
}

// WithoutAuth leaves every method open. [New] requires either [WithAuth] or
// WithoutAuth; the last one passed wins.
func WithoutAuth() Option {
	return func(o *options) {
		o.auth = authOption{set: true, off: true}
	}
}

// WithPublicMethods lets anyone call the methods m without auth. Each method
// is a full name, "/pkg.Service/Method"; [New] rejects any other form.
func WithPublicMethods(m ...string) Option {
	return func(o *options) {
		o.publicMethods = append(o.publicMethods, m...)
	}
}

// WithServiceMethods lets the methods m skip auth; only the peers that the
// policy of [WithAuthzPolicy] allows may call them. Each method is a full
// name, "/pkg.Service/Method", and not one of [WithPublicMethods]. [New]
// requires WithAuthzPolicy with this option, and every Allow rule that covers
// one of m must list Principals, none of them "" or "*".
func WithServiceMethods(m ...string) Option {
	return func(o *options) {
		o.serviceMethods = append(o.serviceMethods, m...)
	}
}

// WithAuthzPolicy checks every call against p before auth, except calls to
// the health and reflection services. [New] rejects a policy that
// authz.NewStatic rejects, and one with Principals unless TLS is enabled with
// client certificates. The last one passed wins.
func WithAuthzPolicy(p AuthzPolicy) Option {
	return func(o *options) {
		o.authz = &p
	}
}

// WithLogger sets the logger of the server. The default is
// logging.New(logging.WithComponent(Component)).
func WithLogger(l *logging.Logger) Option {
	return func(o *options) {
		o.logger = l
	}
}

// WithHealth registers a critical [health.SystemGRPC] check of the listener
// in r when the server starts.
func WithHealth(r *health.Registry) Option {
	return func(o *options) {
		o.health = r
	}
}

// WithPublicEndpoint ignores the incoming trace context and baggage, so a
// call from outside the installation starts a new trace.
func WithPublicEndpoint() Option {
	return func(o *options) {
		o.publicEndpoint = true
	}
}

// WithUnaryInterceptors appends interceptors that run after the built-in
// ones, in the order passed.
func WithUnaryInterceptors(i ...grpc.UnaryServerInterceptor) Option {
	return func(o *options) {
		o.unary = append(o.unary, i...)
	}
}

// WithStreamInterceptors appends interceptors that run after the built-in
// ones, in the order passed.
func WithStreamInterceptors(i ...grpc.StreamServerInterceptor) Option {
	return func(o *options) {
		o.stream = append(o.stream, i...)
	}
}

// WithServerOptions appends gRPC server options. They are applied after the
// defaults and can override them. Pass interceptors with
// [WithUnaryInterceptors] and [WithStreamInterceptors]: grpc.UnaryInterceptor
// and grpc.StreamInterceptor passed here run outside the logging, errors and
// recovery interceptors.
func WithServerOptions(opts ...grpc.ServerOption) Option {
	return func(o *options) {
		o.serverOptions = append(o.serverOptions, opts...)
	}
}
