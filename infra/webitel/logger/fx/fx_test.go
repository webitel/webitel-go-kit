package loggerfx

import (
	"context"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/pubsub/rabbitmq"
	"github.com/webitel/webitel-go-kit/infra/webitel/logger"
)

var (
	_ logger.Publisher = rabbitmq.Publisher(nil)
	_ logger.Publisher = (*rabbitmq.MessagePublisher)(nil)
)

type recordingPublisher struct {
	exchange   string
	routingKey string
}

func (p *recordingPublisher) Publish(_ context.Context, exchange, routingKey string, _ []byte, _ amqp.Table) error {
	p.exchange, p.routingKey = exchange, routingKey

	return nil
}

func TestModule_ProvidesClient(t *testing.T) {
	pub := &recordingPublisher{}
	var c *logger.Client

	app := fx.New(
		fx.NopLogger,
		fx.Provide(fx.Annotate(func() *recordingPublisher { return pub }, fx.As(new(logger.Publisher)))),
		Module(),
		fx.Populate(&c),
	)
	require.NoError(t, app.Err())

	msg, err := logger.NewCreateMessage(1, "127.0.0.1", "5", map[string]any{"name": "a"})
	require.NoError(t, err)

	_, err = c.Send(context.Background(), 1, "cases", msg)
	require.NoError(t, err)
	assert.Equal(t, "logger", pub.exchange)
	assert.Equal(t, "logger.1.cases", pub.routingKey)
}

func TestModule_RequiresPublisher(t *testing.T) {
	err := fx.ValidateApp(Module(), fx.Invoke(func(*logger.Client) {}))

	require.Error(t, err)
	assert.ErrorContains(t, err, "logger.Publisher")
}
