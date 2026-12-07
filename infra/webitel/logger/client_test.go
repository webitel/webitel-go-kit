package logger

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ctxKey struct{}

type recordingPublisher struct {
	calls      int
	ctx        context.Context
	exchange   string
	routingKey string
	body       []byte
	headers    amqp.Table
	err        error
}

func (p *recordingPublisher) Publish(ctx context.Context, exchange, routingKey string, body []byte, headers amqp.Table) error {
	p.calls++
	p.ctx = ctx
	p.exchange = exchange
	p.routingKey = routingKey
	p.body = body
	p.headers = headers
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.err
}

func newTestMessage() *Message {
	return &Message{
		RequiredFields: RequiredFields{UserID: 10, UserIP: "10.0.0.1", Date: 1733400000, Action: "update"},
		Records:        []*Record{{ID: "7", NewState: map[string]any{"name": "x"}}},
	}
}

func TestNew(t *testing.T) {
	pub := &recordingPublisher{}

	tests := []struct {
		name    string
		pub     Publisher
		opts    []Option
		wantErr bool
	}{
		{name: "publisher as argument", pub: pub},
		{name: "publisher via option", opts: []Option{WithPublisher(pub)}},
		{name: "no publisher", wantErr: true},
		{name: "nil publisher option", pub: pub, opts: []Option{WithPublisher(nil)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(tt.pub, tt.opts...)
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, c)
				return
			}
			require.NoError(t, err)
			assert.NotNil(t, c)
		})
	}
}

func TestSend(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKey{}, "req-1")

	tests := []struct {
		name string
		send func(c *Client, msg *Message) error
	}{
		{
			name: "client",
			send: func(c *Client, msg *Message) error {
				_, err := c.Send(ctx, 1, "cases", msg)
				return err
			},
		},
		{
			name: "object client",
			send: func(c *Client, msg *Message) error {
				oc, err := c.ForObject("cases")
				if err != nil {
					return err
				}
				_, err = oc.Send(ctx, 1, msg)
				return err
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub := &recordingPublisher{}
			c, err := New(pub)
			require.NoError(t, err)
			msg := newTestMessage()

			require.NoError(t, tt.send(c, msg))

			assert.Equal(t, 1, pub.calls)
			assert.Equal(t, "logger", pub.exchange)
			assert.Equal(t, "logger.1.cases", pub.routingKey)
			assert.Nil(t, pub.headers)
			assert.Equal(t, "req-1", pub.ctx.Value(ctxKey{}))
			_, err = uuid.Parse(msg.OperationID)
			require.NoError(t, err)
			assert.JSONEq(t, fmt.Sprintf(`{"records":[{"id":"7","newState":{"name":"x"}}],"requiredFields":{"userId":10,"userIp":"10.0.0.1","date":1733400000,"action":"update","operationId":%q}}`, msg.OperationID), string(pub.body))
		})
	}
}

func TestSendReturnsOperationID(t *testing.T) {
	tests := []struct {
		name    string
		send    func(c *Client, msg *Message) (string, error)
		pubErr  error
		wantID  bool
		wantErr error
	}{
		{
			name: "client",
			send: func(c *Client, msg *Message) (string, error) {
				return c.Send(context.Background(), 1, "cases", msg)
			},
			wantID: true,
		},
		{
			name: "object client",
			send: func(c *Client, msg *Message) (string, error) {
				oc, err := c.ForObject("cases")
				if err != nil {
					return "", err
				}
				return oc.Send(context.Background(), 1, msg)
			},
			wantID: true,
		},
		{
			name: "publisher error",
			send: func(c *Client, msg *Message) (string, error) {
				return c.Send(context.Background(), 1, "cases", msg)
			},
			pubErr:  assert.AnError,
			wantID:  true,
			wantErr: assert.AnError,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub := &recordingPublisher{err: tt.pubErr}
			c, err := New(pub)
			require.NoError(t, err)
			msg := newTestMessage()

			id, err := tt.send(c, msg)

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, 1, pub.calls)
			assert.NotEmpty(t, id)
			assert.Equal(t, msg.OperationID, id)
			assert.JSONEq(t, fmt.Sprintf(`{"records":[{"id":"7","newState":{"name":"x"}}],"requiredFields":{"userId":10,"userIp":"10.0.0.1","date":1733400000,"action":"update","operationId":%q}}`, id), string(pub.body))
		})
	}
}

func TestSendValidationErrorReturnsEmptyID(t *testing.T) {
	pub := &recordingPublisher{}
	c, err := New(pub)
	require.NoError(t, err)
	msg := newTestMessage()
	msg.UserIP = ""

	id, err := c.Send(context.Background(), 1, "cases", msg)

	require.Error(t, err)
	assert.Empty(t, id)
	assert.Zero(t, pub.calls)
}

func TestSendPublisherError(t *testing.T) {
	pub := &recordingPublisher{err: assert.AnError}
	c, err := New(pub)
	require.NoError(t, err)

	_, err = c.Send(context.Background(), 1, "cases", newTestMessage())

	require.ErrorIs(t, err, assert.AnError)
}

func TestSendCanceled(t *testing.T) {
	pub := &recordingPublisher{}
	c, err := New(pub)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = c.Send(ctx, 1, "cases", newTestMessage())

	require.ErrorIs(t, err, context.Canceled)
}

func TestObjectClient_ObjClass(t *testing.T) {
	c, err := New(&recordingPublisher{})
	require.NoError(t, err)

	oc, err := c.ForObject("cases")
	require.NoError(t, err)
	assert.Equal(t, "cases", oc.ObjClass())

	_, err = c.ForObject("")
	require.Error(t, err)
}

func TestObjectClient_Send(t *testing.T) {
	valid := func(action Action) *Message {
		return &Message{
			RequiredFields: RequiredFields{UserID: 1, UserIP: "1", Date: 1, Action: action.String(), OperationID: "2"},
			Records:        []*Record{{ID: "1"}},
		}
	}
	invalid := func(mutate func(*Message)) *Message {
		m := valid(CreateAction)
		mutate(m)
		return m
	}

	tests := []struct {
		name     string
		objClass string
		noParent bool
		domainID int64
		message  *Message
		wantErr  bool
	}{
		{name: "create", objClass: "object", domainID: 1, message: valid(CreateAction)},
		{name: "update", objClass: "object", domainID: 1, message: valid(UpdateAction)},
		{name: "delete", objClass: "object", domainID: 1, message: valid(DeleteAction)},
		{name: "no user id", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.UserID = -100 }), wantErr: true},
		{name: "no user ip", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.UserIP = "" }), wantErr: true},
		{name: "no date", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.Date = -100 }), wantErr: true},
		{name: "empty records for create", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.Records = nil }), wantErr: true},
		{name: "unknown action", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.Action = "read" }), wantErr: true},
		{name: "without objclass", domainID: 1, message: valid(CreateAction), wantErr: true},
		{name: "without parent", objClass: "object", noParent: true, domainID: 1, message: valid(CreateAction), wantErr: true},
		{name: "nil message", objClass: "object", domainID: 1, wantErr: true},
		{name: "zero domain", objClass: "object", message: valid(CreateAction), wantErr: true},
		{name: "negative domain", objClass: "object", domainID: -100, message: valid(CreateAction), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub := &recordingPublisher{}
			oc := &ObjectClient{objClass: tt.objClass}
			if !tt.noParent {
				oc.client = &Client{publisher: pub}
			}

			_, err := oc.Send(context.Background(), tt.domainID, tt.message)

			if tt.wantErr {
				require.Error(t, err)
				assert.Zero(t, pub.calls)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, pub.calls)
		})
	}
}

func TestObjectClient_SendNil(t *testing.T) {
	var oc *ObjectClient

	_, err := oc.Send(context.Background(), 1, newTestMessage())

	require.Error(t, err)
}
