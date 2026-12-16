package egress_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

func ExamplePolicy_Control() {
	p := egress.Policy{Allow: []string{"10.0.5.0/24:443"}}

	for _, addr := range []string{"93.184.216.34:443", "93.184.216.34:80", "127.0.0.1:443", "10.0.0.7:443", "10.0.5.7:443", "10.0.5.7:80"} {
		err := p.Control(context.Background(), "tcp", addr, nil)
		fmt.Println(addr, errors.Is(err, egress.ErrDenied))
	}
	// Output:
	// 93.184.216.34:443 false
	// 93.184.216.34:80 false
	// 127.0.0.1:443 true
	// 10.0.0.7:443 true
	// 10.0.5.7:443 false
	// 10.0.5.7:80 true
}

func ExampleParseAllow() {
	allow, err := egress.ParseAllow("db.internal:5432,6432 10.0.5.0/24:8000-8099 [fd00::1]:443")
	if err != nil {
		fmt.Println(err)

		return
	}

	for _, e := range allow {
		fmt.Println(e)
	}

	_, err = egress.ParseAllow("db.internal:9000-8000")
	fmt.Println(err)
	// Output:
	// db.internal:5432,6432
	// 10.0.5.0/24:8000-8099
	// [fd00::1]:443
	// egress: invalid Policy.Allow entry "db.internal:9000-8000": port range "9000-8000" runs backwards
}
