package grpcserver

import (
	"context"

	"google.golang.org/grpc"

	"github.com/webitel/webitel-go-kit/infra/health"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

type Option func(*options)

// AuthFunc returns the context the handler receives.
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

type authOption struct {
	set bool
	fn  AuthFunc
	off bool
}

// WithAuth never applies to the health and reflection services.
func WithAuth(fn AuthFunc) Option {
	return func(o *options) {
		o.auth = authOption{set: true, fn: fn}
	}
}

func WithoutAuth() Option {
	return func(o *options) {
		o.auth = authOption{set: true, off: true}
	}
}

// WithPublicMethods takes full names, "/pkg.Service/Method".
func WithPublicMethods(m ...string) Option {
	return func(o *options) {
		o.publicMethods = append(o.publicMethods, m...)
	}
}

// WithServiceMethods lets m skip auth, so the [WithAuthzPolicy] policy is
// their only check.
func WithServiceMethods(m ...string) Option {
	return func(o *options) {
		o.serviceMethods = append(o.serviceMethods, m...)
	}
}

// WithAuthzPolicy checks every call but health and reflection, before auth.
func WithAuthzPolicy(p AuthzPolicy) Option {
	return func(o *options) {
		o.authz = &p
	}
}

func WithLogger(l *logging.Logger) Option {
	return func(o *options) {
		o.logger = l
	}
}

// WithHealth registers a critical listener check in r on Start.
func WithHealth(r *health.Registry) Option {
	return func(o *options) {
		o.health = r
	}
}

// WithPublicEndpoint ignores the incoming trace context and baggage.
func WithPublicEndpoint() Option {
	return func(o *options) {
		o.publicEndpoint = true
	}
}

// WithUnaryInterceptors adds interceptors that run after the built-in ones.
func WithUnaryInterceptors(i ...grpc.UnaryServerInterceptor) Option {
	return func(o *options) {
		o.unary = append(o.unary, i...)
	}
}

// WithStreamInterceptors adds interceptors that run after the built-in ones.
func WithStreamInterceptors(i ...grpc.StreamServerInterceptor) Option {
	return func(o *options) {
		o.stream = append(o.stream, i...)
	}
}

// Interceptors passed to WithServerOptions run outside logging, errors and
// recovery; use [WithUnaryInterceptors] and [WithStreamInterceptors] instead.
func WithServerOptions(opts ...grpc.ServerOption) Option {
	return func(o *options) {
		o.serverOptions = append(o.serverOptions, opts...)
	}
}
