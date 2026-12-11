package ftsfx

import (
	"context"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/webitel/webitel-go-kit/infra/pubsub/rabbitmq"
	"github.com/webitel/webitel-go-kit/infra/webitel/fts"
)

var (
	_ fts.Publisher = rabbitmq.Publisher(nil)
	_ fts.Publisher = (*rabbitmq.MessagePublisher)(nil)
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

	var c *fts.Client

	app := fx.New(
		fx.NopLogger,
		fx.Provide(fx.Annotate(func() *recordingPublisher { return pub }, fx.As(new(fts.Publisher)))),
		Module(),
		fx.Populate(&c),
	)
	require.NoError(t, app.Err())

	require.NoError(t, c.Create(context.Background(), 1, "cases", int64(5), nil))
	assert.Equal(t, "fts-stock", pub.exchange)
	assert.Equal(t, "create", pub.routingKey)
}

func TestModule_RequiresPublisher(t *testing.T) {
	err := fx.ValidateApp(Module(), fx.Invoke(func(*fts.Client) {}))

	require.Error(t, err)
	assert.ErrorContains(t, err, "fts.Publisher")
}
