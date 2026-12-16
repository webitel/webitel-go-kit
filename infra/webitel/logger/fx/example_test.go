package loggerfx_test

import (
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/pubsub/rabbitmq"
	"github.com/webitel/webitel-go-kit/infra/webitel/logger"

	loggerfx "github.com/webitel/webitel-go-kit/infra/webitel/logger/fx"
)

func ExampleModule() {
	var newPublisher func() (rabbitmq.Publisher, error) // rabbitmq.NewPublisher with the service config

	app := fx.New(
		fx.Provide(fx.Annotate(newPublisher, fx.As(new(logger.Publisher)))),
		loggerfx.Module(),
		fx.Invoke(func(c *logger.Client) { _ = c }),
	)
	_ = app
}
