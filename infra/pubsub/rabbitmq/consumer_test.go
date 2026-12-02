package rabbitmq

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestConsumerFailureKeepsSharedChannel(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)

	shared, err := conn.Channel(context.Background())
	require.NoError(t, err)

	queueCfg, err := NewQueueConfig("rabbitmq-test-missing-queue")
	require.NoError(t, err)

	consumerCfg, err := NewConsumerConfig("rabbitmq-test", WithConsumerReconnectDelay(100*time.Millisecond))
	require.NoError(t, err)

	consumer := NewConsumer(conn, queueCfg, consumerCfg, func(context.Context, amqp.Delivery) error { return nil }, nil)
	require.NoError(t, consumer.Start(context.Background()))

	time.Sleep(1500 * time.Millisecond)

	ch, err := conn.Channel(context.Background())
	require.NoError(t, err)
	require.Same(t, shared, ch)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, consumer.Shutdown(ctx))
	require.NoError(t, conn.Close())
}

func TestNewConsumerConfigLimits(t *testing.T) {
	tests := []struct {
		name    string
		opts    []ConsumerOption
		wantErr bool
	}{
		{name: "defaults"},
		{name: "no processing timeout", opts: []ConsumerOption{WithConsumerProcessingTimeout(0)}},
		{name: "negative processing timeout", opts: []ConsumerOption{WithConsumerProcessingTimeout(-time.Second)}, wantErr: true},
		{name: "max prefetch", opts: []ConsumerOption{WithConsumerPrefetch(65535)}},
		{name: "negative prefetch", opts: []ConsumerOption{WithConsumerPrefetch(-1)}, wantErr: true},
		{name: "prefetch over uint16", opts: []ConsumerOption{WithConsumerPrefetch(65536)}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewConsumerConfig("tag", tt.opts...)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestProcessMessageNack(t *testing.T) {
	tests := []struct {
		name        string
		handlerErr  error
		redelivered bool
		wantRequeue bool
	}{
		{name: "first failure requeues", handlerErr: errors.New("boom"), wantRequeue: true},
		{name: "repeated failure dead-letters", handlerErr: errors.New("boom"), redelivered: true},
		{name: "reject dead-letters at once", handlerErr: fmt.Errorf("%w: bad payload", ErrReject)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newUnitConsumer(&ConsumerConfig{ProcessingTimeout: time.Second},
				func(context.Context, amqp.Delivery) error { return tt.handlerErr })

			ack := &testAcknowledger{}
			c.processMessage(context.Background(), amqp.Delivery{Acknowledger: ack, Redelivered: tt.redelivered})

			require.True(t, ack.nacked)
			require.Equal(t, tt.wantRequeue, ack.requeue)
		})
	}
}

func TestProcessMessageWithoutTimeout(t *testing.T) {
	var hasDeadline bool
	c := newUnitConsumer(&ConsumerConfig{}, func(ctx context.Context, _ amqp.Delivery) error {
		_, hasDeadline = ctx.Deadline()
		return nil
	})

	ack := &testAcknowledger{}
	c.processMessage(context.Background(), amqp.Delivery{Acknowledger: ack})

	require.False(t, hasDeadline)
	require.True(t, ack.acked)
}

func TestConsumerPrefetch(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)
	defer conn.Close()

	queue := declareTestQueue(t, conn, "rabbitmq-test-prefetch", nil)
	publishTest(t, conn, queue, 5)

	release := make(chan struct{})
	consumer := startTestConsumer(t, conn, queue, func(ctx context.Context, _ amqp.Delivery) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}, WithConsumerPrefetch(2))

	// One message in the handler, one buffered: three stay ready.
	require.Eventually(t, func() bool { return readyMessages(t, conn, queue) == 3 }, 5*time.Second, 50*time.Millisecond)
	require.Never(t, func() bool { return readyMessages(t, conn, queue) < 3 }, 300*time.Millisecond, 50*time.Millisecond)

	close(release)
	require.Eventually(t, func() bool { return readyMessages(t, conn, queue) == 0 }, 5*time.Second, 50*time.Millisecond)

	stopTestConsumer(t, consumer)
}

func TestConsumerRejectDeadLetters(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)
	defer conn.Close()

	dlx := "rabbitmq-test-reject-dlx"
	dlq := declareTestQueue(t, conn, "rabbitmq-test-reject-dlq", nil)
	queue := declareTestQueue(t, conn, "rabbitmq-test-reject", amqp.Table{"x-dead-letter-exchange": dlx})

	ch, err := conn.NewChannel(context.Background())
	require.NoError(t, err)
	require.NoError(t, ch.ExchangeDeclare(dlx, "fanout", false, false, false, false, nil))
	require.NoError(t, ch.QueueBind(dlq, "", dlx, false, nil))
	_ = ch.Close()
	t.Cleanup(func() {
		if ch, err := conn.NewChannel(context.Background()); err == nil {
			_ = ch.ExchangeDelete(dlx, false, false)
			_ = ch.Close()
		}
	})
	publishTest(t, conn, queue, 1)

	var calls atomic.Int32
	consumer := startTestConsumer(t, conn, queue, func(context.Context, amqp.Delivery) error {
		calls.Add(1)
		return fmt.Errorf("%w: bad payload", ErrReject)
	})

	require.Eventually(t, func() bool { return readyMessages(t, conn, dlq) == 1 }, 5*time.Second, 50*time.Millisecond)
	require.Equal(t, int32(1), calls.Load())

	stopTestConsumer(t, consumer)
}

func newUnitConsumer(cfg *ConsumerConfig, handler HandleFunc) *MessageConsumer {
	c := &MessageConsumer{
		queue:     &QueueConfig{Name: "q"},
		consumer:  cfg,
		handler:   handler,
		workerSem: make(chan struct{}, 1),
		logger:    componentLogger(nil),
		tracer:    newTracer(nil),
	}
	c.workerSem <- struct{}{}
	c.wg.Add(1)

	return c
}

// declareTestQueue declares a queue that is deleted after the test.
func declareTestQueue(t *testing.T, conn *Connection, name string, args amqp.Table) string {
	t.Helper()

	ch, err := conn.NewChannel(context.Background())
	require.NoError(t, err)
	defer ch.Close()

	_, _ = ch.QueueDelete(name, false, false, false)
	if ch.IsClosed() {
		ch, err = conn.NewChannel(context.Background())
		require.NoError(t, err)
	}
	_, err = ch.QueueDeclare(name, true, false, false, false, args)
	require.NoError(t, err)

	t.Cleanup(func() {
		cleanup, err := conn.NewChannel(context.Background())
		if err != nil {
			return
		}
		_, _ = cleanup.QueueDelete(name, false, false, false)
		_ = cleanup.Close()
	})

	return name
}

func publishTest(t *testing.T, conn *Connection, queue string, count int) {
	t.Helper()

	ch, err := conn.NewChannel(context.Background())
	require.NoError(t, err)
	defer ch.Close()

	for i := range count {
		require.NoError(t, ch.PublishWithContext(context.Background(), "", queue, false, false,
			amqp.Publishing{Body: []byte(fmt.Sprint(i))}))
	}
}

func readyMessages(t *testing.T, conn *Connection, queue string) int {
	t.Helper()

	ch, err := conn.NewChannel(context.Background())
	require.NoError(t, err)
	defer ch.Close()

	q, err := ch.QueueDeclarePassive(queue, true, false, false, false, nil)
	require.NoError(t, err)

	return q.Messages
}

func startTestConsumer(t *testing.T, conn *Connection, queue string, handler HandleFunc, opts ...ConsumerOption) *MessageConsumer {
	t.Helper()

	queueCfg, err := NewQueueConfig(queue)
	require.NoError(t, err)
	consumerCfg, err := NewConsumerConfig("rabbitmq-test", append([]ConsumerOption{
		WithConsumerReconnectDelay(100 * time.Millisecond),
	}, opts...)...)
	require.NoError(t, err)

	consumer := NewConsumer(conn, queueCfg, consumerCfg, handler, nil)
	require.NoError(t, consumer.Start(context.Background()))

	return consumer
}

func stopTestConsumer(t *testing.T, consumer *MessageConsumer) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	require.NoError(t, consumer.Shutdown(ctx))
}
