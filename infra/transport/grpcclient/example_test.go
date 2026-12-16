package grpcclient_test

import (
	"context"
	"fmt"

	testgrpc "google.golang.org/grpc/interop/grpc_testing"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/pkg/errors"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
)

func ExampleDial() {
	var d discovery.Discovery // for example, the provider from discoveryfx

	conn, err := grpcclient.Dial("discovery:///storage",
		grpcclient.Config{
			TLS: grpcclient.TLS{Enabled: true, CA: "/certs/ca.pem", Cert: "/certs/tls.crt", Key: "/certs/tls.key"},
		},
		grpcclient.WithDiscovery(d),
		grpcclient.WithSelector(discovery.MinVersion("26.02.0")),
	)
	if err != nil {
		fmt.Println(err)

		return
	}
	defer conn.Close()

	ctx := discovery.ContextWithInstance(context.Background(), "storage-1")

	_, err = testgrpc.NewTestServiceClient(conn).EmptyCall(ctx, &testgrpc.Empty{})
	fmt.Println(errors.Code(err), errors.ID(err))
}

func ExampleDial_egress() {
	conn, err := grpcclient.Dial("hooks.example.com:443", grpcclient.Config{},
		grpcclient.WithEgressPolicy(egress.Policy{Ports: []uint16{443}}),
	)
	if err != nil {
		fmt.Println(err)

		return
	}
	defer conn.Close()

	_, err = testgrpc.NewTestServiceClient(conn).EmptyCall(context.Background(), &testgrpc.Empty{})
	if errors.Is(err, egress.ErrDenied) {
		fmt.Println("the target resolves to an address the policy refuses")
	}
}
