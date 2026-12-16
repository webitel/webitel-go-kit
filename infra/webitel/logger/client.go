// Package logger publishes the audit log of object changes to the logger service.
package logger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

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

// Publisher of infra/pubsub/rabbitmq satisfies Publisher.
type Publisher interface {
	Publish(ctx context.Context, exchange, routingKey string, body []byte, headers amqp.Table) error
}

type Client struct {
	publisher Publisher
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
	if objClass == "" {
		return "", errors.New("logger: no object")
	}

	if message == nil {
		return "", errors.New("logger: message required")
	}

	if domainID <= 0 {
		return "", errors.New("logger: domain required")
	}

	if err = ValidateMessage(message); err != nil {
		return "", err
	}

	message.OperationID = uuid.NewString()

	body, err := json.Marshal(message)
	if err != nil {
		return "", err
	}

	if err = c.publisher.Publish(ctx, Exchange, formatKey(domainID, objClass), body, nil); err != nil {
		return message.OperationID, err
	}

	return message.OperationID, nil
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
