package grpcserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/auth"
	"github.com/grpc-ecosystem/go-grpc-middleware/v2/interceptors/selector"
	"google.golang.org/grpc"
)

// publicServices are the method prefixes of the services that auth lets
// through on every server.
var publicServices = []string{
	"/grpc.health.v1.Health/",
	"/grpc.reflection.v1.ServerReflection/",
	"/grpc.reflection.v1alpha.ServerReflection/",
}

// authInterceptors returns the interceptors that call the AuthFunc of
// [WithAuth] for every method that needs auth.
func (s *Server) authInterceptors() (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor) {
	fn := auth.AuthFunc(s.opts.auth.fn)
	m := authMatcher(s.opts.publicMethods)
	return selector.UnaryServerInterceptor(auth.UnaryServerInterceptor(fn), m),
		selector.StreamServerInterceptor(auth.StreamServerInterceptor(fn), m)
}

// authMatcher matches the methods that need auth: all but skip and the
// public services.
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

// checkMethods returns an error for the first of methods that is not a full
// method name "/pkg.Service/Method"; opt names the option they came from.
func checkMethods(opt string, methods []string) error {
	for _, m := range methods {
		svc, method, ok := strings.Cut(strings.TrimPrefix(m, "/"), "/")
		if !strings.HasPrefix(m, "/") || !ok || svc == "" || method == "" ||
			strings.Contains(method, "/") || strings.Contains(m, "*") {
			return fmt.Errorf("grpcserver: %s: method %q is not \"/pkg.Service/Method\"", opt, m)
		}
	}
	return nil
}
