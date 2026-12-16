package grpcclient

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"
)

func TestTimeout(t *testing.T) {
	t.Run("default applies without deadline", func(t *testing.T) {
		c := dialTest(t, "passthrough:///"+startServer(t, &testService{
			emptyCall: func(ctx context.Context, _ int32) error {
				<-ctx.Done()

				return ctx.Err()
			},
		}), Config{Timeout: 50 * time.Millisecond})

		start := time.Now()
		_, err := c.EmptyCall(t.Context(), &testgrpc.Empty{})
		assert.Equal(t, codes.DeadlineExceeded, status.Code(err))
		assert.Less(t, time.Since(start), time.Second)
	})

	t.Run("caller deadline is kept", func(t *testing.T) {
		var left time.Duration

		c := dialTest(t, "passthrough:///"+startServer(t, &testService{
			emptyCall: func(ctx context.Context, _ int32) error {
				d, ok := ctx.Deadline()
				if !ok {
					return status.Error(codes.Internal, "no deadline")
				}

				left = time.Until(d)

				return nil
			},
		}), Config{Timeout: 50 * time.Millisecond})

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		_, err := c.EmptyCall(ctx, &testgrpc.Empty{})
		require.NoError(t, err)
		assert.Greater(t, left, time.Second)
	})

	t.Run("stream has no deadline", func(t *testing.T) {
		hasDeadline := true
		c := dialTest(t, "passthrough:///"+startServer(t, &testService{
			outputCall: func(srv grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
				_, hasDeadline = srv.Context().Deadline()

				return nil
			},
		}), Config{Timeout: 50 * time.Millisecond})

		s, err := outputCall(t.Context(), c)
		require.NoError(t, err)
		_, err = s.Recv()
		require.Error(t, err) // io.EOF
		assert.False(t, hasDeadline)
	})
}
