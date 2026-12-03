package rabbitmq

import (
	"context"
	"errors"
	"fmt"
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

func TestProcessMessageSettle(t *testing.T) {
	boom := errors.New("boom")

	tests := []struct {
		name        string
		redeliver   bool
		cancelled   bool
		handlerErr  error
		wantNack    bool
		wantRequeue bool
	}{
		{name: "reject_dead_letters_at_once", handlerErr: fmt.Errorf("%w: bad payload", ErrConsumerReject), wantNack: true},
		{name: "cancelled_failure_stays_unsettled", redeliver: true, cancelled: true, handlerErr: boom},
		{name: "cancelled_failure_without_option_is_nacked", cancelled: true, handlerErr: boom, wantNack: true, wantRequeue: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := newUnitConsumer(&ConsumerConfig{RedeliverOnCancel: tt.redeliver},
				func(context.Context, amqp.Delivery) error { return tt.handlerErr })

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tt.cancelled {
				cancel()
			}

			ack := &testAcknowledger{}
			c.processMessage(ctx, amqp.Delivery{Acknowledger: ack})

			require.False(t, ack.acked)
			require.Equal(t, tt.wantNack, ack.nacked)
			require.Equal(t, tt.wantRequeue, ack.requeue)
		})
	}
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

func TestConsumerChannelCloseCancelsHandler(t *testing.T) {
	defer goleak.VerifyNone(t)

	conn := newTestConnection(t)
	defer conn.Close()

	queue := declareTestQueue(t, conn, "rabbitmq-test-channel-close", nil)
	// The second message keeps the loop waiting for the only worker, not for
	// deliveries, so only the close notification can cancel the handler.
	publishTest(t, conn, queue, 2)

	started := make(chan struct{})
	redelivered := make(chan bool, 2)
	consumer := startTestConsumer(t, conn, queue, func(ctx context.Context, msg amqp.Delivery) error {
		if string(msg.Body) != "0" {
			return nil
		}
		if !msg.Redelivered {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		}
		redelivered <- msg.Redelivered
		return nil
	}, WithConsumerPrefetch(2), WithConsumerRedeliverOnCancel(true), WithConsumerProcessingTimeout(0))

	<-started
	conn.mu.RLock()
	_ = conn.conn.Close()
	conn.mu.RUnlock()

	select {
	case r := <-redelivered:
		require.True(t, r)
	case <-time.After(10 * time.Second):
		t.Fatal("message was not redelivered")
	}
	require.Eventually(t, func() bool { return readyMessages(t, conn, queue) == 0 }, 5*time.Second, 50*time.Millisecond)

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
