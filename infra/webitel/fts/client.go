// Package fts publishes object changes to the fts-stock exchange, from which
// webitel-fts indexes them.
package fts

import (
	"context"
	"errors"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Exchange is the exchange that receives all messages; webitel-fts declares it.
const Exchange = "fts-stock"

// Publisher sends a message to an exchange. It is satisfied by Publisher of
// infra/pubsub/rabbitmq.
type Publisher interface {
	Publish(ctx context.Context, exchange, routingKey string, body []byte, headers amqp.Table) error
}

// Client publishes object changes to Exchange.
type Client struct {
	publisher Publisher
}

// New returns a Client that publishes through pub. It returns an error if pub
// is nil.
func New(pub Publisher) (*Client, error) {
	if pub == nil {
		return nil, errors.New("publisher is nil")
	}

	return &Client{publisher: pub}, nil
}

// Create publishes the creation of the object id with the document row.
func (c *Client) Create(ctx context.Context, domainID int64, objectName string, id, row any) error {
	return c.publish(ctx, MessageCreate, domainID, objectName, id, row)
}

// Update publishes the change of the object id with the new document row.
func (c *Client) Update(ctx context.Context, domainID int64, objectName string, id, row any) error {
	return c.publish(ctx, MessageUpdate, domainID, objectName, id, row)
}

// Delete publishes the removal of the object id.
func (c *Client) Delete(ctx context.Context, domainID int64, objectName string, id any) error {
	return c.publish(ctx, MessageDelete, domainID, objectName, id, nil)
}

func (c *Client) publish(ctx context.Context, routingKey string, domainID int64, objectName string, id, row any) error {
	body, err := NewMessageJSON(domainID, objectName, id, row)
	if err != nil {
		return err
	}

	return c.publisher.Publish(ctx, Exchange, routingKey, body, nil)
}
