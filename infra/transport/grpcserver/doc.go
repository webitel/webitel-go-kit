// Package grpcserver runs a gRPC server with the transport defaults of the
// kit: TLS from reloaded PEM files, OpenTelemetry metrics and traces, message
// size and keepalive limits, and a bounded graceful stop.
//
// A server is built from the deployment [Config] and code [Option] values,
// gets its services registered, and then starts and stops with the
// application:
//
//	srv, err := grpcserver.New(cfg, grpcserver.WithAuth(authFn), grpcserver.WithLogger(log))
//	if err != nil {
//		return err
//	}
//	pb.RegisterContactsServer(srv, handler)
//	if err := srv.Start(ctx); err != nil {
//		return err
//	}
//	defer func() {
//		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
//		defer cancel()
//		_ = srv.Stop(ctx)
//	}()
//
// [New] requires [WithAuth] or [WithoutAuth]. [Server.Endpoint] returns the
// URL to register in service discovery.
package grpcserver
