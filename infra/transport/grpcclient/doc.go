// Package grpcclient dials gRPC services with the transport defaults of the
// kit: TLS from reloaded PEM files, retries, the selector_round_robin
// balancer, service discovery targets, OpenTelemetry metrics and traces,
// keepalive and an optional egress policy.
//
// A connection is built from the deployment [Config] and code [Option]
// values:
//
//	conn, err := grpcclient.Dial("discovery:///storage", cfg,
//		grpcclient.WithDiscovery(registry),
//		grpcclient.WithLogger(log),
//		grpcclient.WithUserAgent("cases/26.02.0"),
//	)
//	if err != nil {
//		return err
//	}
//	defer conn.Close()
//
// A target with the discovery scheme requires [WithDiscovery]; any other
// target is resolved by gRPC as usual.
package grpcclient
