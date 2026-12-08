package grpcserver

import (
	"context"
	"fmt"
	"slices"
	"strings"

	middleware "github.com/grpc-ecosystem/go-grpc-middleware/v2"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/selector"
	"google.golang.org/grpc"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

var publicServices = []string{
	"/grpc.health.v1.Health/",
	"/grpc.reflection.v1.ServerReflection/",
	"/grpc.reflection.v1alpha.ServerReflection/",
}

func (s *Server) authInterceptors() (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor) {
	m := authMatcher(slices.Concat(s.opts.publicMethods, s.opts.serviceMethods))

	return selector.UnaryServerInterceptor(unaryAuth(s.opts.auth.fn), m),
		selector.StreamServerInterceptor(streamAuth(s.opts.auth.fn), m)
}

// Unlike go-grpc-middleware's auth, unaryAuth ignores the service's AuthFuncOverride.
func unaryAuth(fn AuthFunc) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		ctx, err := authenticate(ctx, fn)
		if err != nil {
			return nil, err
		}

		return handler(ctx, req)
	}
}

func streamAuth(fn AuthFunc) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx, err := authenticate(ss.Context(), fn)
		if err != nil {
			return err
		}

		return handler(srv, &middleware.WrappedServerStream{ServerStream: ss, WrappedContext: ctx})
	}
}

func authenticate(ctx context.Context, fn AuthFunc) (context.Context, error) {
	ctx, err := fn(ctx)
	if err != nil {
		return nil, err
	}

	if ctx == nil {
		return nil, errors.Internal("grpcserver: AuthFunc returned a nil context")
	}

	return ctx, nil
}

func authMatcher(skip []string) selector.Matcher {
	set := make(map[string]struct{}, len(skip))
	for _, m := range skip {
		set[m] = struct{}{}
	}

	return selector.MatchFunc(func(_ context.Context, c interceptors.CallMeta) bool {
		method := c.FullMethod()
		if _, ok := set[method]; ok {
			return false
		}

		for _, prefix := range publicServices {
			if strings.HasPrefix(method, prefix) {
				return false
			}
		}

		return true
	})
}

func checkMethods(opt string, methods []string) error {
	for _, m := range methods {
		if !isFullMethod(m) {
			return fmt.Errorf("grpcserver: %s: method %q is not \"/pkg.Service/Method\"", opt, m)
		}
	}

	return nil
}

func isFullMethod(m string) bool {
	svc, method, ok := strings.Cut(strings.TrimPrefix(m, "/"), "/")

	return strings.HasPrefix(m, "/") && ok && svc != "" && method != "" &&
		!strings.Contains(method, "/") && !strings.Contains(m, "*")
}
