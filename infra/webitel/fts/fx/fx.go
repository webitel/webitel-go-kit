package ftsfx

import (
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/webitel/fts"
)

// Module does not close the fts.Publisher it takes from the graph.
func Module() fx.Option {
	return fx.Module("fts", fx.Provide(fts.New))
}
