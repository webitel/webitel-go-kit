package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/webitel/webitel-go-kit/pkg/logging"
)

var (
	ErrConsumerChannelClosed = errors.New("rabbitmq consumer channel closed")
	ErrConsumerStartFailed   = errors.New("rabbitmq consumer start failed")
	ErrShutdownTimeout       = errors.New("rabbitmq shutdown timeout")

	// ErrConsumerReject marks a handler error that no redelivery can fix: the message
	// is nacked without requeue, so the queue dead-letters it at once.
	ErrConsumerReject = errors.New("rabbitmq consumer reject message")
)

type HandleFunc func(ctx context.Context, msg amqp.Delivery) error

type Consumer interface {
	Start(ctx context.Context) error
	Shutdown(ctx context.Context) error
}

var _ Consumer = (*MessageConsumer)(nil)

// ConsumerConfig holds configuration for the consumer.
type ConsumerConfig struct {
	Tag               string
	MaxWorkers        int
	ReconnectDelay    time.Duration
	ProcessingTimeout time.Duration
	// QOSPrefetch is the basic.qos prefetch count, in messages.
	QOSPrefetch       int
	RedeliverOnCancel bool
	TracerProvider    trace.TracerProvider
}

// ConsumerOption defines a function to modify ConsumerConfig.
type ConsumerOption func(*ConsumerConfig)

// NewConsumerConfig creates a ConsumerConfig with required tag and applies options.
// Validation is done after applying options.
func NewConsumerConfig(tag string, opts ...ConsumerOption) (*ConsumerConfig, error) {
	if tag == "" {
		return nil, errors.New("tag is required")
	}

	cfg := &ConsumerConfig{
		Tag:               tag,
		MaxWorkers:        1,                // default 1 worker
		ReconnectDelay:    5 * time.Second,  // default 5s reconnect delay
		ProcessingTimeout: 30 * time.Second, // default 30s processing timeout
	}

	for _, opt := range opts {
		opt(cfg)
	}

	if cfg.MaxWorkers <= 0 {
		return nil, errors.New("max workers must be > 0")
	}
	if cfg.ReconnectDelay <= 0 {
		return nil, errors.New("reconnect delay must be > 0")
	}
	if cfg.ProcessingTimeout < 0 {
		return nil, errors.New("processing timeout must be >= 0")
	}
	if cfg.QOSPrefetch < 0 || cfg.QOSPrefetch > math.MaxUint16 {
		return nil, errors.New("prefetch must be within [0, 65535]")
	}

	return cfg, nil
}

// WithConsumerMaxWorkers sets the number of concurrent workers for the consumer.
func WithConsumerMaxWorkers(workers int) ConsumerOption {
	return func(c *ConsumerConfig) {
		c.MaxWorkers = workers
	}
}

// WithConsumerReconnectDelay sets delay before reconnect attempts.
func WithConsumerReconnectDelay(d time.Duration) ConsumerOption {
	return func(c *ConsumerConfig) {
		c.ReconnectDelay = d
	}
}

// WithConsumerProcessingTimeout sets timeout for processing each message; zero
// disables it.
func WithConsumerProcessingTimeout(d time.Duration) ConsumerOption {
	return func(c *ConsumerConfig) {
		c.ProcessingTimeout = d
	}
}

// WithConsumerPrefetch limits unacknowledged messages on the consumer channel;
// zero leaves the broker default (no limit).
func WithConsumerPrefetch(count int) ConsumerOption {
	return func(c *ConsumerConfig) {
		c.QOSPrefetch = count
	}
}

// WithConsumerRedeliverOnCancel leaves a message unsettled when its handler
// fails after the channel closed or the consumer stopped, so the broker
// redelivers it instead of a nack moving it on.
func WithConsumerRedeliverOnCancel(redeliver bool) ConsumerOption {
	return func(c *ConsumerConfig) {
		c.RedeliverOnCancel = redeliver
	}
}

// WithConsumerTracerProvider sets provider for process spans. Global provider is used when not set.
func WithConsumerTracerProvider(tp trace.TracerProvider) ConsumerOption {
	return func(c *ConsumerConfig) {
		c.TracerProvider = tp
	}
}

type MessageConsumer struct {
	broker    *Connection
	queue     *QueueConfig
	consumer  *ConsumerConfig
	handler   HandleFunc
	wg        sync.WaitGroup
	cancel    context.CancelFunc
	workerSem chan struct{}
	logger    *logging.Logger
	tracer    trace.Tracer
}

// NewConsumer returns a consumer of queueCfg. A nil logger uses [logging.New].
func NewConsumer(
	broker *Connection,
	queueCfg *QueueConfig,
	consumerCfg *ConsumerConfig,
	handler HandleFunc,
	logger *logging.Logger,
) *MessageConsumer {
	return &MessageConsumer{
		broker:   broker,
		queue:    queueCfg,
		consumer: consumerCfg,
		handler:  handler,
		logger: componentLogger(logger).With(logging.KV(
			semconv.MessagingDestinationSubscriptionName(queueCfg.Name),
		)),
		workerSem: make(chan struct{}, consumerCfg.MaxWorkers),
		tracer:    newTracer(consumerCfg.TracerProvider),
	}
}

func (c *MessageConsumer) Start(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	c.cancel = cancel

	c.wg.Add(1)
	go c.consumeLoop(ctx)
	return nil
}

func (c *MessageConsumer) consumeLoop(ctx context.Context) {
	defer c.wg.Done()
	retryDelay := time.Second

	for {
		select {
		case <-ctx.Done():
			return
		default:
			ch, err := c.broker.NewChannel(ctx)
			if err != nil {
				c.logger.ErrorCtx(ctx, "open channel", logging.Err(err))
				time.Sleep(retryDelay)
				retryDelay = min(retryDelay*2, c.consumer.ReconnectDelay)
				continue
			}

			err = c.consumeMessages(ctx, ch)
			_ = ch.Close()

			if err != nil {
				c.logger.ErrorCtx(ctx, "consuming failed", logging.Err(err))
				time.Sleep(retryDelay)
				retryDelay = min(retryDelay*2, c.consumer.ReconnectDelay)
				continue
			}

			retryDelay = time.Second
		}
	}
}

func (c *MessageConsumer) consumeMessages(ctx context.Context, ch *amqp.Channel) error {
	if c.consumer.QOSPrefetch > 0 {
		if err := ch.Qos(c.consumer.QOSPrefetch, 0, false); err != nil {
			return fmt.Errorf("%w: set prefetch: %v", ErrConsumerStartFailed, err)
		}
	}

	msgs, err := ch.Consume(
		c.queue.Name,
		c.consumer.Tag,
		false, // autoAck
		c.queue.Exclusive,
		false, // noLocal
		false, // noWait
		nil,   // args
	)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConsumerStartFailed, err)
	}

	// Handlers are cancelled once the channel closes, since they can no longer
	// settle; ch is closed on return, so in-flight deliveries finish first.
	handlerCtx, stop := context.WithCancel(ctx)
	closed := ch.NotifyClose(make(chan *amqp.Error, 1))

	var inflight sync.WaitGroup
	defer inflight.Wait()
	defer stop()

	inflight.Add(1)
	go func() {
		defer inflight.Done()

		select {
		case <-closed:
			stop()
		case <-handlerCtx.Done():
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-msgs:
			if !ok {
				return ErrConsumerChannelClosed
			}

			select {
			case c.workerSem <- struct{}{}:
				c.wg.Add(1)
				inflight.Add(1)
				go func() {
					defer inflight.Done()
					c.processMessage(handlerCtx, msg)
				}()
			case <-ctx.Done():
				return nil
			}
		}
	}
}

func (c *MessageConsumer) processMessage(ctx context.Context, msg amqp.Delivery) {
	defer func() {
		<-c.workerSem
		c.wg.Done()
	}()

	processCtx, cancel := ctx, context.CancelFunc(func() {})
	if c.consumer.ProcessingTimeout > 0 {
		processCtx, cancel = context.WithTimeout(ctx, c.consumer.ProcessingTimeout)
	}
	defer cancel()

	processCtx, span := startProcessSpan(processCtx, c.tracer, c.queue.Name, msg)
	defer span.End()

	if err := c.handler(processCtx, msg); err != nil {
		failSpan(span, err)
		c.logger.ErrorCtx(processCtx, "message handling failed", logging.Err(err))

		if c.consumer.RedeliverOnCancel && ctx.Err() != nil {
			c.logger.WarnCtx(processCtx, "message left unsettled for redelivery")
			return
		}

		settleErr := c.settle(processCtx, operationNack, msg, func() error {
			return msg.Nack(false, !msg.Redelivered && !errors.Is(err, ErrConsumerReject))
		})
		if settleErr != nil {
			c.logger.ErrorCtx(processCtx, "failed to Nack message", logging.Err(settleErr))
		}

		return
	}

	settleErr := c.settle(processCtx, operationAck, msg, func() error {
		return msg.Ack(false)
	})
	if settleErr != nil {
		c.logger.ErrorCtx(processCtx, "ack message", logging.Err(settleErr))
	}
}

func (c *MessageConsumer) settle(ctx context.Context, operation string, msg amqp.Delivery, settle func() error) error {
	_, span := startSettleSpan(ctx, c.tracer, operation, c.queue.Name, msg)
	defer span.End()

	err := settle()
	if err != nil {
		failSpan(span, err)
	}

	return err
}

func (c *MessageConsumer) Shutdown(ctx context.Context) error {
	c.cancel()

	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %v", ErrShutdownTimeout, ctx.Err())
	}
}
