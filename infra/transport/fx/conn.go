package transportfx

import (
	"context"
	"fmt"
	"strconv"

	"go.uber.org/fx"
	"google.golang.org/grpc"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Conn provides the *grpc.ClientConn to target, named "grpcclient:<target>",
// and closes it when the application stops, after [Server] has stopped. It
// reads an optional discovery.DiscoveryProvider and an optional
// *logging.Logger from the graph and passes them to grpcclient.Dial before
// opts. A second Conn with the same target fails the application build.
//
// Take the connection through [Client], or with the tag
// `name:"grpcclient:<target>"` (quote the whole name).
func Conn(target string, cfg grpcclient.Config, opts ...grpcclient.Option) fx.Option {
	return fx.Provide(fx.Annotate(
		func(lc fx.Lifecycle, d discovery.DiscoveryProvider, l *logging.Logger) (*grpc.ClientConn, connMarker, error) {
			cc, err := dialConn(lc, target, cfg, d, l, opts)

			return cc, connMarker{}, err
		},
		fx.ParamTags(``, `optional:"true"`, `optional:"true"`),
		fx.ResultTags(nameTag(target), connsGroup),
	))
}

// connMarker goes to the connsGroup, which [Server] takes, so every Conn
// appends its stop hook before the server does and closes after it.
type connMarker struct{}

const connsGroup = `group:"transportfx.conns"`

func dialConn(
	lc fx.Lifecycle,
	target string,
	cfg grpcclient.Config,
	d discovery.DiscoveryProvider,
	l *logging.Logger,
	opts []grpcclient.Option,
) (*grpc.ClientConn, error) {
	var all []grpcclient.Option
	if d != nil {
		all = append(all, grpcclient.WithDiscovery(d))
	}

	if l != nil {
		all = append(all, grpcclient.WithLogger(l))
	}

	all = append(all, opts...)

	conn, err := grpcclient.Dial(target, cfg, all...)
	if err != nil {
		return nil, fmt.Errorf("transportfx: conn %q: %w", target, err)
	}

	lc.Append(fx.Hook{
		OnStop: func(context.Context) error { return conn.Close() },
	})

	return conn, nil
}

// Client provides a T made by newClient, usually a generated New...Client
// function, over the connection of a [Conn] to the same target.
func Client[T any](target string, newClient func(grpc.ClientConnInterface) T) fx.Option {
	return fx.Provide(fx.Annotate(
		func(cc *grpc.ClientConn) T { return newClient(cc) },
		fx.ParamTags(nameTag(target)),
	))
}

func nameTag(target string) string {
	return "name:" + strconv.Quote("grpcclient:"+target)
}
