package grpcserver

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"
)

func TestRecovery(t *testing.T) {
	const panicMsg = `{"id":"api.process.panic","detail":"internal error","code":500,"status":"Internal Server Error"}`

	tests := []struct {
		name   string
		method string
		svc    func(panicOnce func()) *testService
		opts   func(panicOnce func()) []Option
		call   func(context.Context, testgrpc.TestServiceClient) error
	}{
		{
			name:   "unary handler",
			method: "UnaryCall",
			svc: func(panicOnce func()) *testService {
				return &testService{
					unaryCall: func(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
						panicOnce()

						return &testgrpc.SimpleResponse{}, nil
					},
				}
			},
			call: unaryCall,
		},
		{
			name:   "stream handler",
			method: "StreamingOutputCall",
			svc: func(panicOnce func()) *testService {
				return &testService{
					streamingOutputCall: func(_ *testgrpc.StreamingOutputCallRequest, stream grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
						panicOnce()

						return stream.Send(&testgrpc.StreamingOutputCallResponse{})
					},
				}
			},
			call: streamCall,
		},
		{
			name:   "service interceptor",
			method: "UnaryCall",
			opts: func(panicOnce func()) []Option {
				return []Option{WithUnaryInterceptors(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
					panicOnce()

					return handler(ctx, req)
				})}
			},
			call: unaryCall,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var panicked atomic.Bool

			panicOnce := func() {
				if !panicked.Swap(true) {
					panic("secret panic value")
				}
			}

			svc := &testService{}
			if tt.svc != nil {
				svc = tt.svc(panicOnce)
			}

			exp := recordSpans(t)
			rec := logtest.NewRecorder()

			opts := []Option{debugLogger(rec)}
			if tt.opts != nil {
				opts = append(opts, tt.opts(panicOnce)...)
			}

			_, conn := startServer(t, svc, Config{}, opts...)

			rec.Reset()

			client := testgrpc.NewTestServiceClient(conn)

			err := tt.call(t.Context(), client)
			st := status.Convert(err)
			require.Equal(t, codes.Internal, st.Code(), "error: %v", err)
			require.JSONEq(t, panicMsg, st.Message())

			records := componentRecords(rec)
			require.Len(t, records, 1)
			assert.Equal(t, logging.LevelError.Severity(), records[0].Severity())
			assert.Contains(t, recordAttr(records[0], semconv.ExceptionStacktraceKey).AsString(), "recovery_test.go")
			span := serverSpan(t, exp, tt.method)
			assert.Contains(t, exceptionAttr(span, semconv.ExceptionStacktraceKey), "recovery_test.go")

			require.NoError(t, tt.call(t.Context(), client))
		})
	}
}
