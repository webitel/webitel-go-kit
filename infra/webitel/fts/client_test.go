package fts

import (
	"context"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ctxKey struct{}

type recordingPublisher struct {
	calls      int
	ctxValue   any
	exchange   string
	routingKey string
	body       []byte
	headers    amqp.Table
	err        error
}

func (p *recordingPublisher) Publish(ctx context.Context, exchange, routingKey string, body []byte, headers amqp.Table) error {
	p.calls++
	p.ctxValue = ctx.Value(ctxKey{})
	p.exchange = exchange
	p.routingKey = routingKey
	p.body = body
	p.headers = headers

	if err := ctx.Err(); err != nil {
		return err
	}

	return p.err
}

func newClient(t *testing.T, pub Publisher) *Client {
	t.Helper()

	c, err := New(pub)
	require.NoError(t, err)

	return c
}

func TestNew(t *testing.T) {
	c, err := New(nil)

	require.Error(t, err)
	assert.Nil(t, c)

	c, err = New(&recordingPublisher{})

	require.NoError(t, err)
	assert.NotNil(t, c)
}

func TestClient(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKey{}, "req-1")
	row := map[string]any{"subject": "printer"}

	tests := []struct {
		name       string
		call       func(c *Client) error
		routingKey string
		body       string
	}{
		{
			name:       "create",
			call:       func(c *Client) error { return c.Create(ctx, 1, "cases", int64(5), row) },
			routingKey: "create",
			body:       `{"id":"5","domain_id":1,"object_name":"cases","body":{"subject":"printer"}}`,
		},
		{
			name:       "update",
			call:       func(c *Client) error { return c.Update(ctx, 1, "cases", int64(5), row) },
			routingKey: "update",
			body:       `{"id":"5","domain_id":1,"object_name":"cases","body":{"subject":"printer"}}`,
		},
		{
			name:       "delete numeric id",
			call:       func(c *Client) error { return c.Delete(ctx, 1, "cases", int64(5)) },
			routingKey: "delete",
			body:       `{"id":"5","domain_id":1,"object_name":"cases"}`,
		},
		{
			name:       "delete string id",
			call:       func(c *Client) error { return c.Delete(ctx, 1, "cases", "a-1") },
			routingKey: "delete",
			body:       `{"id":"a-1","domain_id":1,"object_name":"cases"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub := &recordingPublisher{}

			require.NoError(t, tt.call(newClient(t, pub)))

			assert.Equal(t, 1, pub.calls)
			assert.Equal(t, "fts-stock", pub.exchange)
			assert.Equal(t, tt.routingKey, pub.routingKey)
			assert.JSONEq(t, tt.body, string(pub.body))
			assert.Nil(t, pub.headers)
			assert.Equal(t, "req-1", pub.ctxValue)
		})
	}
}

func TestClientPublisherError(t *testing.T) {
	pub := &recordingPublisher{err: assert.AnError}

	err := newClient(t, pub).Create(context.Background(), 1, "cases", 1, map[string]any{"a": 1})

	require.ErrorIs(t, err, assert.AnError)
}

func TestClientMarshalError(t *testing.T) {
	pub := &recordingPublisher{}

	err := newClient(t, pub).Create(context.Background(), 1, "cases", 1, make(chan int))

	require.Error(t, err)
	assert.Zero(t, pub.calls)
}

func TestClientCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := newClient(t, &recordingPublisher{}).Delete(ctx, 1, "cases", 1)

	require.ErrorIs(t, err, context.Canceled)
}
