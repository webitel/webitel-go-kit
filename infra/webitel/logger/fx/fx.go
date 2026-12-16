package loggerfx

import (
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/webitel/logger"
)

// Module does not close the logger.Publisher it takes from the graph.
func Module() fx.Option {
	return fx.Module("logger", fx.Provide(logger.New))
}
