// Package transportfx wires the gRPC transport of the kit into an fx
// application: Server provides a *grpcserver.Server, starts it on the
// application's start and stops it on stop.
//
//	fx.New(
//		fx.StopTimeout(30*time.Second),
//		healthfx.Module(healthfx.Config{HTTPAddr: cfg.Health.Addr}),
//		discoveryfx.Module(discoveryfx.Config{Addr: cfg.Consul.Addr, Name: "cases"}),
//		transportfx.Server(grpcserver.Config{Addr: cfg.GRPC.Addr}, grpcserver.WithAuth(authFn)),
//		fx.Invoke(func(s *grpcserver.Server, h *handler.Cases) { pb.RegisterCasesServer(s, h) }),
//	)
package transportfx
