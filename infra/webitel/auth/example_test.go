package auth

import (
	"context"
	"fmt"

	authgrpc "buf.build/gen/go/webitel/webitel-go/grpc/go/_gogrpc"
	"google.golang.org/grpc"
)

// Full service wiring; grpcserver of infra/transport runs the AuthFunc as an interceptor
// (infra/webitel/auth/fx provides it in an fx application):
//
//	client, err := auth.Dial(discovery, grpcclient.Config{TLS: tlsCfg})
//	if err != nil {
//		return err
//	}
//	defer client.Close()
//
//	authorizer, err := auth.NewAuthorizer(client, webitelAPI)
//	if err != nil {
//		return err
//	}
//
//	srv, err := grpcserver.New(cfg, grpcserver.WithAuth(authorizer.Authorize))
//
// Public methods are left out with grpcserver.WithPublicMethods; health and reflection skip auth by default.
func ExampleNewAuthorizer() {
	var conn grpc.ClientConnInterface // connection to go.webitel.app
	var webitelAPI any                // the generated pb.WebitelAPI

	client := New(authgrpc.NewAuthClient(conn))
	defer func() { _ = client.Close() }()
	authorizer, err := NewAuthorizer(client, webitelAPI)
	if err != nil {
		panic(err)
	}
	_ = authorizer.Authorize
}

// A service without WebitelAPI passes client.Authenticate as the AuthFunc instead.
func ExampleClient_Authenticate() {
	var conn grpc.ClientConnInterface // connection to go.webitel.app

	client := New(authgrpc.NewAuthClient(conn))
	defer func() { _ = client.Close() }()
	_ = client.Authenticate
}

// A handler reads the caller from the context; s.RequiresRBAC(parentClass, action) is for parent objects.
func ExampleSessionFromContext() {
	handler := func(ctx context.Context) error {
		s, ok := SessionFromContext(ctx)
		if !ok || !s.CanAccess("forms", ActionRead) {
			return ErrPermission
		}
		if RequiresRBAC(ctx) {
			fmt.Println("restrict records to the roles of", s.ACLRoles())
		}

		return nil
	}
	_ = handler
}
