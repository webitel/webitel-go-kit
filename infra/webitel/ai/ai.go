// Package ai is the client of AI Hub (webitel-ai-hub): text generation,
// embeddings, rerank, speech and voice or chat sessions on the AI profiles of a
// domain.
//
// The client is thin. AI Hub calls the providers, chooses the fallback and keeps
// the usage; the client only opens the connection and never repeats a call,
// because a repeated call is a new paid one.
//
// AI Hub takes the domain from the access token, so every call needs the
// x-webitel-access metadata.
package ai

import (
	"fmt"
	"time"

	"google.golang.org/grpc"

	aigrpc "buf.build/gen/go/webitel/ai/grpc/go/v1/aiv1grpc"

	"github.com/webitel/webitel-go-kit/infra/discovery"
	"github.com/webitel/webitel-go-kit/infra/transport/grpcclient"
	"github.com/webitel/webitel-go-kit/pkg/logging"
)

// Component names the package in log records.
const Component logging.Component = "github.com/webitel/webitel-go-kit/infra/webitel/ai"

const (
	// DefaultService is how AI Hub registers itself in service discovery.
	DefaultService = "webitel-ai-hub"
	// DefaultTimeout bounds a unary call without a deadline. It is a little more
	// than AI Hub waits for a provider, so the caller gets the error of AI Hub.
	DefaultTimeout = 310 * time.Second
)

// Client calls AI Hub. It has the methods of both services of the contract and
// is safe for concurrent use. The owner of a Client made by Dial must Close it.
type Client struct {
	aigrpc.InferenceServiceClient
	aigrpc.SessionServiceClient

	// Set by Dial only; New never closes the caller's connection.
	conn   *grpc.ClientConn
	logger *logging.Logger
}

// New returns a Client on an own connection. The connection must not retry calls.
func New(conn grpc.ClientConnInterface) *Client {
	return &Client{
		InferenceServiceClient: aigrpc.NewInferenceServiceClient(conn),
		SessionServiceClient:   aigrpc.NewSessionServiceClient(conn),
		logger:                 logging.New(logging.WithComponent(Component)),
	}
}

// Dial connects to AI Hub through service discovery. A zero cfg.Timeout means
// DefaultTimeout.
func Dial(d discovery.Discovery, cfg grpcclient.Config, opts ...Option) (*Client, error) {
	o := options{service: DefaultService}
	for _, f := range opts {
		f(&o)
	}

	if d == nil {
		return nil, fmt.Errorf("ai: dial %s: nil discovery", o.service)
	}

	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}

	all := append([]grpcclient.Option{grpcclient.WithDiscovery(d), grpcclient.WithLogger(o.logger)}, o.client...)
	// The last option wins: a retry would pay the provider twice.
	all = append(all, grpcclient.WithRetry(grpcclient.RetryPolicy{MaxAttempts: 1}))

	conn, err := grpcclient.Dial("discovery:///"+o.service, cfg, all...)
	if err != nil {
		return nil, fmt.Errorf("ai: dial %s: %w", o.service, err)
	}

	c := New(conn)
	c.conn = conn

	if o.logger != nil {
		c.logger = o.logger.WithComponent(Component)
	}

	return c, nil
}

// Close closes the connection made by Dial.
func (c *Client) Close() error {
	if c.conn == nil {
		return nil
	}

	return c.conn.Close()
}

type options struct {
	service string
	logger  *logging.Logger
	client  []grpcclient.Option
}

// Option configures Dial.
type Option func(*options)

// WithService sets the discovery name of AI Hub; an empty one keeps DefaultService.
func WithService(name string) Option {
	return func(o *options) {
		if name != "" {
			o.service = name
		}
	}
}

// WithLogger sets the logger of the connection and of failed tools.
func WithLogger(l *logging.Logger) Option {
	return func(o *options) { o.logger = l }
}

// WithClientOptions adds options of the connection, for example
// grpcclient.WithForwardedToken. Retries stay off whatever the options say.
func WithClientOptions(opts ...grpcclient.Option) Option {
	return func(o *options) { o.client = append(o.client, opts...) }
}
