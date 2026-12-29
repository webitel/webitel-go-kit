package logger

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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
		wantErr bool
	}{
		{name: "publisher", pub: pub},
		{name: "no publisher", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(tt.pub)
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
		send func(c *Client, msg *Message) (string, error)
	}{
		{
			name: "client",
			send: func(c *Client, msg *Message) (string, error) {
				return c.Send(ctx, 1, "cases", msg)
			},
		},
		{
			name: "object client",
			send: func(c *Client, msg *Message) (string, error) {
				oc, err := c.ForObject("cases")
				if err != nil {
					return "", err
				}

				return oc.Send(ctx, 1, msg)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pub := &recordingPublisher{}
			c, err := New(pub)
			require.NoError(t, err)

			msg := newTestMessage()

			id, err := tt.send(c, msg)
			require.NoError(t, err)

			assert.Equal(t, 1, pub.calls)
			assert.Equal(t, "logger", pub.exchange)
			assert.Equal(t, "logger.1.cases", pub.routingKey)
			assert.Nil(t, pub.headers)
			assert.Equal(t, "req-1", pub.ctxValue)

			_, err = uuid.Parse(id)
			require.NoError(t, err)
			assert.Equal(t, id, msg.OperationID)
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

	msg := newTestMessage()

	id, err := c.Send(context.Background(), 1, "cases", msg)

	require.ErrorIs(t, err, assert.AnError)
	assert.NotEmpty(t, id)
	assert.Equal(t, msg.OperationID, id)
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
		{name: "read", objClass: "object", domainID: 1, message: valid(ReadAction)},
		{name: "no user id", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.UserID = -100 }), wantErr: true},
		{name: "no user ip", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.UserIP = "" }), wantErr: true},
		{name: "no date", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.Date = -100 }), wantErr: true},
		{name: "empty records for create", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.Records = nil }), wantErr: true},
		{name: "unknown action", objClass: "object", domainID: 1, message: invalid(func(m *Message) { m.Action = "approve" }), wantErr: true},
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

// blockingPublisher holds every publish until release is closed.
type blockingPublisher struct {
	release chan struct{}
	err     error

	mu       sync.Mutex
	calls    int
	ctxValue any
	ctxErr   error
	key      string
}

func (p *blockingPublisher) Publish(ctx context.Context, _, routingKey string, _ []byte, _ amqp.Table) error {
	<-p.release

	p.mu.Lock()
	defer p.mu.Unlock()

	p.calls++
	p.ctxValue, p.ctxErr, p.key = ctx.Value(ctxKey{}), ctx.Err(), routingKey

	return p.err
}

func TestSendAsync(t *testing.T) {
	tests := []struct {
		name    string
		pubErr  error
		wantLog bool
	}{
		{name: "sent"},
		{name: "publish error is logged", pubErr: assert.AnError, wantLog: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer

			prev := slog.Default()

			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			pub := &blockingPublisher{release: make(chan struct{}), err: tt.pubErr}
			c, err := New(pub)
			require.NoError(t, err)

			msg := newTestMessage()

			// The request ends before the publish, which must still go out with the request's values.
			ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "req-1"))
			id, err := c.SendAsync(ctx, 1, "cases", msg)
			require.NoError(t, err)

			cancel()
			close(pub.release)

			require.NoError(t, c.Close(context.Background()))

			assert.Equal(t, msg.OperationID, id)
			assert.Equal(t, 1, pub.calls)
			assert.Equal(t, "req-1", pub.ctxValue)
			require.NoError(t, pub.ctxErr)
			assert.Equal(t, "logger.1.cases", pub.key)
			assert.Equal(t, tt.wantLog, strings.Contains(logs.String(), "operation_id="+id))
		})
	}
}

func TestSendAsync_Error(t *testing.T) {
	pub := &recordingPublisher{}

	open, err := New(pub)
	require.NoError(t, err)

	closed, err := New(pub)
	require.NoError(t, err)
	require.NoError(t, closed.Close(context.Background()))

	invalid := newTestMessage()
	invalid.UserIP = ""

	tests := []struct {
		name string
		c    *Client
		msg  *Message
	}{
		{name: "invalid message", c: open, msg: invalid},
		{name: "closed client", c: closed, msg: newTestMessage()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, err := tt.c.SendAsync(context.Background(), 1, "cases", tt.msg)

			require.Error(t, err)
			assert.Empty(t, id)
			assert.Empty(t, tt.msg.OperationID)
			assert.Zero(t, pub.calls)
		})
	}
}

func TestClose_StopsWaitingWhenContextDone(t *testing.T) {
	pub := &blockingPublisher{release: make(chan struct{})}
	defer close(pub.release)

	c, err := New(pub)
	require.NoError(t, err)

	_, err = c.SendAsync(context.Background(), 1, "cases", newTestMessage())
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	require.ErrorIs(t, c.Close(ctx), context.DeadlineExceeded)
}
