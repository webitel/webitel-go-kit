// Package transportfx wires the gRPC transport of the kit into an fx
// application: Server provides a *grpcserver.Server, starts it on the
// application's start and stops it on stop. Conn provides a client connection
// to a target and closes it on stop; Client provides a typed client over it.
//
//	fx.New(
//		fx.StopTimeout(30*time.Second),
//		healthfx.Module(healthfx.Config{HTTPAddr: cfg.Health.Addr}),
//		discoveryfx.Module(discoveryfx.Config{Addr: cfg.Consul.Addr, Name: "cases"}),
//		transportfx.Server(grpcserver.Config{Addr: cfg.GRPC.Addr}, grpcserver.WithAuth(authFn)),
//		transportfx.Conn("discovery:///storage", grpcclient.Config{}),
//		transportfx.Client("discovery:///storage", storage.NewFileServiceClient),
//		fx.Invoke(func(s *grpcserver.Server, h *handler.Cases) { pb.RegisterCasesServer(s, h) }),
//	)
package transportfx
