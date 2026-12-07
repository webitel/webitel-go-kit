package discovery_test

import (
	"context"
	"fmt"

	"github.com/webitel/webitel-go-kit/infra/discovery"
)

var instances = []*discovery.ServiceInstance{
	{Id: "a", Version: "26.02.0", Metadata: map[string]string{"dc": "dc1"}},
	{Id: "b", Version: "26.01.3", Metadata: map[string]string{"dc": "dc2"}},
	{Id: "c", Version: "26.03.1", Metadata: map[string]string{"dc": "dc2"}},
}

func ids(instances []*discovery.ServiceInstance) []string {
	out := make([]string, 0, len(instances))
	for _, in := range instances {
		out = append(out, in.Id)
	}

	return out
}

func ExampleMatch() {
	dc2 := discovery.Match(func(in *discovery.ServiceInstance) bool { return in.Metadata["dc"] == "dc2" })
	fmt.Println(ids(dc2(instances)))
	// Output:
	// [b c]
}

func ExampleAll() {
	fmt.Println(ids(discovery.All(discovery.MinVersion("26.02.0"), discovery.Metadata("dc", "dc2"))(instances)))
	// A nil selector does not filter.
	fmt.Println(ids(discovery.All(nil, discovery.MinVersion("26.02.0"))(instances)))
	// Output:
	// [c]
	// [a c]
}

func ExamplePrefer() {
	fmt.Println(ids(discovery.Prefer(discovery.Metadata("dc", "dc3"), discovery.Metadata("dc", "dc2"))(instances)))
	// No selector keeps anything, so all instances are left.
	fmt.Println(ids(discovery.Prefer(discovery.Metadata("dc", "dc3"))(instances)))
	// Output:
	// [b c]
	// [a b c]
}

func ExampleContextWithSelector() {
	ctx := discovery.ContextWithSelector(context.Background(), discovery.MinVersion("26.02.0"))
	ctx = discovery.ContextWithInstance(ctx, "c") // narrows the selector above
	ctx = discovery.ContextWithSelector(ctx, nil) // no filter: ctx is returned as is

	s, _ := discovery.SelectorFromContext(ctx)
	fmt.Println(ids(s(instances)))
	// Output:
	// [c]
}
