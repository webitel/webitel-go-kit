package grpcclient

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

func TestErrorsInterceptor(t *testing.T) {
	notFound := status.Error(codes.NotFound,
		`{"id":"storage.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}`)
	errLocal := stderrors.New("local")

	tests := []struct {
		name      string
		emptyCall func(context.Context, int32) error
		ctxTO     time.Duration
		opts      []Option
		wantCode  codes.Code
		wantID    string
		wantText  string
		wantIs    error
	}{
		{
			name:      "gateway body",
			emptyCall: func(context.Context, int32) error { return notFound },
			wantCode:  codes.NotFound,
			wantID:    "storage.file.not_found",
			wantText:  "file 7 not found",
		},
		{
			name:      "plain status",
			emptyCall: func(context.Context, int32) error { return status.Error(codes.Unavailable, "upstream reset") },
			opts:      []Option{WithRetry(RetryPolicy{MaxAttempts: 1})},
			wantCode:  codes.Unavailable,
			wantText:  "upstream reset",
		},
		{
			name: "deadline",
			emptyCall: func(ctx context.Context, _ int32) error {
				<-ctx.Done()

				return ctx.Err()
			},
			ctxTO:    10 * time.Millisecond,
			wantCode: codes.DeadlineExceeded,
		},
		{
			name: "service interceptor is inside",
			opts: []Option{WithUnaryInterceptors(func(context.Context, string, any, any, *grpc.ClientConn, grpc.UnaryInvoker, ...grpc.CallOption) error {
				return status.Error(codes.Aborted, "x")
			})},
			wantCode: codes.Aborted,
			wantText: "x",
		},
		{
			name: "status wrapping an error",
			opts: []Option{WithUnaryInterceptors(func(context.Context, string, any, any, *grpc.ClientConn, grpc.UnaryInvoker, ...grpc.CallOption) error {
				return fmt.Errorf("%w: %w", errLocal, status.Error(codes.Aborted, "x"))
			})},
			wantCode: codes.Aborted,
			wantText: "x",
			wantIs:   errLocal,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := dial(t, "passthrough:///"+startServer(t, &testService{emptyCall: tt.emptyCall}), Config{}, tt.opts...)
			ctx := t.Context()

			if tt.ctxTO > 0 {
				var cancel context.CancelFunc

				ctx, cancel = context.WithTimeout(ctx, tt.ctxTO)
				defer cancel()
			}

			err := call(ctx, c)
			require.Error(t, err)
			assert.Equal(t, tt.wantCode, errors.Code(err))
			assert.Equal(t, tt.wantCode, status.Code(err))
			assert.Equal(t, tt.wantID, errors.ID(err))

			if tt.wantText != "" {
				assert.Equal(t, tt.wantText, err.Error())
			}

			if tt.wantIs != nil {
				assert.ErrorIs(t, err, tt.wantIs)
			}
		})
	}
}

// streamEnd serves two messages on StreamingOutputCall, then ends the stream
// with end, and returns the error of the Recv after the messages.
func streamEnd(t *testing.T, end error) error {
	t.Helper()

	c := dial(t, "passthrough:///"+startServer(t, &testService{
		outputCall: func(srv grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
			for range 2 {
				if err := srv.Send(&testgrpc.StreamingOutputCallResponse{}); err != nil {
					return err
				}
			}

			return end
		},
	}), Config{})

	s, err := outputCall(t.Context(), c)
	require.NoError(t, err)

	for range 2 {
		_, err = s.Recv()
		require.NoError(t, err)
	}

	_, err = s.Recv()

	return err
}

func TestErrorsInterceptor_StreamEOF(t *testing.T) {
	require.Equal(t, io.EOF, streamEnd(t, nil))
}

func TestErrorsInterceptor_StreamError(t *testing.T) {
	err := streamEnd(t, status.Error(codes.PermissionDenied,
		`{"id":"storage.file.forbidden","detail":"no access","code":403,"status":"Forbidden"}`))

	assert.Equal(t, codes.PermissionDenied, errors.Code(err))
	assert.Equal(t, "storage.file.forbidden", errors.ID(err))
	assert.Equal(t, "no access", err.Error())
}

func TestErrorsInterceptor_Convert(t *testing.T) {
	coded := errors.New("boom", errors.WithCode(codes.NotFound))

	tests := []struct {
		name string
		err  error
		same bool
	}{
		{name: "nil"},
		{name: "eof", err: io.EOF, same: true},
		{name: "not a status", err: io.ErrUnexpectedEOF, same: true},
		{name: "already coded", err: coded, same: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := convertError(tt.err)
			if tt.same {
				assert.Same(t, tt.err, got)

				return
			}

			assert.NoError(t, got)
		})
	}
}
