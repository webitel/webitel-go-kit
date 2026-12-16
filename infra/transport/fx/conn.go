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

// Conn names the connection "grpcclient:<target>" and closes it after [Server]
// has stopped.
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

// connMarker makes [Server] depend on every Conn, so the conns close after it.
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

// Client needs a [Conn] to the same target.
func Client[T any](target string, newClient func(grpc.ClientConnInterface) T) fx.Option {
	return fx.Provide(fx.Annotate(
		func(cc *grpc.ClientConn) T { return newClient(cc) },
		fx.ParamTags(nameTag(target)),
	))
}

func nameTag(target string) string {
	return "name:" + strconv.Quote("grpcclient:"+target)
}
