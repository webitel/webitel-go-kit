// Package loggerfx wires infra/webitel/logger into an fx application: it
// provides *logger.Client on top of the logger.Publisher of the graph.
//
// The module does not own the publisher and does not close it. A service puts
// its publisher into the graph as logger.Publisher, for example one that also
// serves the fts client:
//
//	fx.New(
//		fx.Provide(fx.Annotate(newRabbitPublisher, fx.As(new(fts.Publisher), new(logger.Publisher)))),
//		ftsfx.Module(),
//		loggerfx.Module(),
//	)
//
// Without logger.Publisher in the graph the application does not start.
package loggerfx

import (
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/webitel/logger"
)

// Module provides *logger.Client. It needs a logger.Publisher in the graph.
func Module() fx.Option {
	return fx.Module("logger", fx.Provide(func(p logger.Publisher) (*logger.Client, error) {
		return logger.New(p)
	}))
}
