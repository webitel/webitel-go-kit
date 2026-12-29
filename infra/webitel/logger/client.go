// Package logger publishes the audit log of object changes to the logger service.
package logger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

type Action string

func (a Action) String() string {
	return string(a)
}

const (
	CreateAction Action = "create"
	UpdateAction Action = "update"
	DeleteAction Action = "delete"
	ReadAction   Action = "read"
)

const Exchange = "logger"

// sendTimeout is short so a pending send fits into the service stop budget.
const sendTimeout = 5 * time.Second

// Publisher of infra/pubsub/rabbitmq satisfies Publisher.
type Publisher interface {
	Publish(ctx context.Context, exchange, routingKey string, body []byte, headers amqp.Table) error
}

type Client struct {
	publisher Publisher

	mu      sync.RWMutex
	closed  bool
	pending sync.WaitGroup
}

type ObjectClient struct {
	objClass string
	client   *Client
}

func New(pub Publisher) (*Client, error) {
	if pub == nil {
		return nil, errors.New("logger: publisher is nil")
	}

	return &Client{publisher: pub}, nil
}

func (c *Client) ForObject(objClass string) (*ObjectClient, error) {
	if objClass == "" {
		return nil, errors.New("logger: object required")
	}

	return &ObjectClient{
		objClass: objClass,
		client:   c,
	}, nil
}

// Send sets message.OperationID and returns it, also when publishing fails.
func (c *Client) Send(ctx context.Context, domainID int64, objClass string, message *Message) (operationID string, err error) {
	body, err := prepare(domainID, objClass, message)
	if err != nil {
		return "", err
	}

	if err = c.publisher.Publish(ctx, Exchange, formatKey(domainID, objClass), body, nil); err != nil {
		return message.OperationID, err
	}

	return message.OperationID, nil
}

// SendAsync validates the message and sets message.OperationID, then publishes it in the background, so a canceled ctx
// does not drop it. A failed publish is logged with slog.Default. Close waits for the pending sends.
func (c *Client) SendAsync(ctx context.Context, domainID int64, objClass string, message *Message) (operationID string, err error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.closed {
		return "", errors.New("logger: client is closed")
	}

	body, err := prepare(domainID, objClass, message)
	if err != nil {
		return "", err
	}

	c.pending.Add(1)

	id, key := message.OperationID, formatKey(domainID, objClass)

	go func() {
		defer c.pending.Done()

		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
		defer cancel()

		if err := c.publisher.Publish(ctx, Exchange, key, body, nil); err != nil {
			slog.ErrorContext(ctx, "logger: send in the background", "routing_key", key, "operation_id", id, "err", err)
		}
	}()

	return id, nil
}

// Close refuses new SendAsync calls and waits for the pending ones until ctx is done. It does not close the Publisher.
func (c *Client) Close(ctx context.Context) error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()

	done := make(chan struct{})

	go func() {
		c.pending.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("logger: wait for background sends: %w", ctx.Err())
	}
}

func prepare(domainID int64, objClass string, message *Message) ([]byte, error) {
	if objClass == "" {
		return nil, errors.New("logger: no object")
	}

	if message == nil {
		return nil, errors.New("logger: message required")
	}

	if domainID <= 0 {
		return nil, errors.New("logger: domain required")
	}

	if err := ValidateMessage(message); err != nil {
		return nil, err
	}

	message.OperationID = uuid.NewString()

	return json.Marshal(message)
}

func (c *ObjectClient) Send(ctx context.Context, domainID int64, message *Message) (operationID string, err error) {
	if c == nil {
		return "", errors.New("logger: object client is nil")
	}

	if c.client == nil {
		return "", errors.New("logger: no parent logger")
	}

	return c.client.Send(ctx, domainID, c.objClass, message)
}

func (c *ObjectClient) ObjClass() string {
	return c.objClass
}

func formatKey(domainID int64, objClass string) string {
	return fmt.Sprintf("logger.%d.%s", domainID, objClass)
}

func ValidateMessage(message *Message) error {
	var errs []error

	if message == nil {
		return errors.New("logger: message required")
	}

	if message.UserIP == "" {
		errs = append(errs, errors.New("user ip required"))
	}

	if message.UserID <= 0 {
		errs = append(errs, errors.New("user id required"))
	}

	if message.Date <= 0 {
		errs = append(errs, errors.New("date required"))
	}

	switch message.Action {
	case CreateAction.String():
		fallthrough
	case UpdateAction.String():
		if message.Records == nil {
			errs = append(errs, errors.New("records required"))
		}
	case DeleteAction.String(), ReadAction.String():
	default:
		return errors.New("logger: invalid action")
	}

	if len(errs) == 0 {
		return nil
	}

	return fmt.Errorf("logger: invalid message: %w", errors.Join(errs...))
}
