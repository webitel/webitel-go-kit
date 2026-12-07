// Package fts publishes object changes for webitel-fts to index.
package fts

import (
	"context"
	"errors"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Exchange is declared by webitel-fts.
const Exchange = "fts-stock"

// Publisher of infra/pubsub/rabbitmq satisfies Publisher.
type Publisher interface {
	Publish(ctx context.Context, exchange, routingKey string, body []byte, headers amqp.Table) error
}

type Client struct {
	publisher Publisher
}

func New(pub Publisher) (*Client, error) {
	if pub == nil {
		return nil, errors.New("fts: publisher is nil")
	}

	return &Client{publisher: pub}, nil
}

func (c *Client) Create(ctx context.Context, domainID int64, objectName string, id, row any) error {
	return c.publish(ctx, MessageCreate, domainID, objectName, id, row)
}

func (c *Client) Update(ctx context.Context, domainID int64, objectName string, id, row any) error {
	return c.publish(ctx, MessageUpdate, domainID, objectName, id, row)
}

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
