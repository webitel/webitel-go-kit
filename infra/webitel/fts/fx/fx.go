// Package ftsfx wires infra/webitel/fts into an fx application: it provides
// *fts.Client on top of the fts.Publisher of the graph.
//
// The module does not own the publisher and does not close it. A service puts
// its publisher into the graph as fts.Publisher, for example one that also
// serves the logger client:
//
//	fx.New(
//		fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(new(fts.Publisher), new(logger.Publisher)))),
//		ftsfx.Module(),
//		loggerfx.Module(),
//	)
//
// Without fts.Publisher in the graph the application does not start.
package ftsfx

import (
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/webitel/fts"
)

// Module provides *fts.Client. It needs an fts.Publisher in the graph.
func Module() fx.Option {
	return fx.Module("fts", fx.Provide(fts.New))
}
