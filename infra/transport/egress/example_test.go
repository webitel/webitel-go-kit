package egress_test

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

func ExamplePolicy_Control() {
	p := egress.Policy{
		Allow: []netip.Prefix{netip.MustParsePrefix("10.0.5.0/24")},
		Ports: []uint16{443},
	}

	for _, addr := range []string{"93.184.216.34:443", "93.184.216.34:80", "127.0.0.1:443", "10.0.0.7:443", "10.0.5.7:443"} {
		err := p.Control(context.Background(), "tcp", addr, nil)
		fmt.Println(addr, errors.Is(err, egress.ErrDenied))
	}
	// Output:
	// 93.184.216.34:443 false
	// 93.184.216.34:80 true
	// 127.0.0.1:443 true
	// 10.0.0.7:443 true
	// 10.0.5.7:443 false
}
