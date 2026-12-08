// Package logger publishes the audit log of object changes to the logger
// exchange, from which the logger service stores it.
package logger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

// Action is the kind of change a Message describes.
type Action string

// String returns the action as it is written to the message.
func (a Action) String() string {
	return string(a)
}

// Actions of a Message.
const (
	CreateAction Action = "create"
	UpdateAction Action = "update"
	DeleteAction Action = "delete"
	ReadAction   Action = "read"
)

// Exchange is the exchange that receives all messages.
const Exchange = "logger"

// Publisher sends a message to an exchange. It is satisfied by Publisher of
// infra/pubsub/rabbitmq.
type Publisher interface {
	Publish(ctx context.Context, exchange, routingKey string, body []byte, headers amqp.Table) error
}

// Client publishes audit messages to Exchange.
type Client struct {
	publisher Publisher
}

// ObjectClient is a Client bound to one object class.
type ObjectClient struct {
	objClass string
	client   *Client
}

// Option configures a Client.
type Option func(*Client) error

// WithPublisher sets the publisher of the Client.
func WithPublisher(publisher Publisher) Option {
	return func(c *Client) error {
		if publisher == nil {
			return errors.New("publisher is nil")
		}
		c.publisher = publisher
		return nil
	}
}

// New returns a Client that publishes through pub, unless an Option replaces it.
func New(pub Publisher, opts ...Option) (*Client, error) {
	c := &Client{publisher: pub}
	for _, opt := range opts {
		if err := opt(c); err != nil {
			return nil, err
		}
	}
	if c.publisher == nil {
		return nil, errors.New("publisher is nil")
	}
	return c, nil
}

// ForObject returns the Client bound to the object class objClass.
func (c *Client) ForObject(objClass string) (*ObjectClient, error) {
	if objClass == "" {
		return nil, errors.New("object required")
	}
	return &ObjectClient{
		objClass: objClass,
		client:   c,
	}, nil
}

// Send validates message and publishes it for the object class objClass of the
// domain domainID. It sets the operation ID of message and returns it.
//
// A publisher error is returned together with the operation ID, because the
// message may have reached the broker. A validation error returns an empty ID.
func (c *Client) Send(ctx context.Context, domainID int64, objClass string, message *Message) (operationID string, err error) {
	if objClass == "" {
		return "", errors.New("no object")
	}
	if message == nil {
		return "", errors.New("message required")
	}
	if domainID <= 0 {
		return "", errors.New("domain required")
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

// Send publishes message for the object class of c and returns its operation
// ID, with the same errors as Client.Send.
func (c *ObjectClient) Send(ctx context.Context, domainID int64, message *Message) (operationID string, err error) {
	if c == nil {
		return "", errors.New("logger is nil")
	}
	if c.client == nil {
		return "", errors.New("no parent logger")
	}

	return c.client.Send(ctx, domainID, c.objClass, message)
}

// ObjClass returns the object class of c.
func (c *ObjectClient) ObjClass() string {
	return c.objClass
}

func formatKey(domainID int64, objClass string) string {
	return fmt.Sprintf("logger.%d.%s", domainID, objClass)
}

// ValidateMessage returns an error describing what the logger service requires
// and message lacks: user IP, user ID, date, a known action and records for
// create and update.
func ValidateMessage(message *Message) error {
	var errs []error
	if message == nil {
		return errors.New("message required")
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
	case DeleteAction.String():
	default:
		return errors.New("invalid action")
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.Join(errs...)
}
