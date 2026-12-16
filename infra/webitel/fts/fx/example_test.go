package ftsfx_test

import (
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/pubsub/rabbitmq"
	"github.com/webitel/webitel-go-kit/infra/webitel/fts"

	ftsfx "github.com/webitel/webitel-go-kit/infra/webitel/fts/fx"
)

func ExampleModule() {
	var newPublisher func() (rabbitmq.Publisher, error) // rabbitmq.NewPublisher with the service config

	app := fx.New(
		fx.Provide(fx.Annotate(newPublisher, fx.As(new(fts.Publisher)))),
		ftsfx.Module(),
		fx.Invoke(func(c *fts.Client) { _ = c }),
	)
	_ = app
}
