package grpcserver

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"
)

func TestLoggingInterceptor(t *testing.T) {
	const (
		unaryMethod  = "/grpc.testing.TestService/UnaryCall"
		streamMethod = "/grpc.testing.TestService/StreamingOutputCall"
	)

	tests := []struct {
		name         string
		call         func(context.Context, testgrpc.TestServiceClient) error
		handlerErr   error
		wantMethod   string
		wantCode     codes.Code
		wantStatus   string
		wantSeverity logging.Level
		wantErr      string // text in the error attribute
	}{
		{
			name:         "ok",
			call:         unaryCall,
			wantMethod:   unaryMethod,
			wantCode:     codes.OK,
			wantStatus:   "OK",
			wantSeverity: logging.LevelDebug,
		},
		{
			name:         "client code",
			call:         unaryCall,
			handlerErr:   errors.NotFound("file 7 not found"),
			wantMethod:   unaryMethod,
			wantCode:     codes.NotFound,
			wantStatus:   "NOT_FOUND",
			wantSeverity: logging.LevelInfo,
			wantErr:      "file 7 not found",
		},
		{
			name:         "internal",
			call:         unaryCall,
			handlerErr:   errors.Internal("pq: relation users does not exist"),
			wantMethod:   unaryMethod,
			wantCode:     codes.Internal,
			wantStatus:   "INTERNAL",
			wantSeverity: logging.LevelError,
			wantErr:      "pq: relation",
		},
		{
			name:         "unavailable status",
			call:         unaryCall,
			handlerErr:   status.Error(codes.Unavailable, "x"),
			wantMethod:   unaryMethod,
			wantCode:     codes.Unavailable,
			wantStatus:   "UNAVAILABLE",
			wantSeverity: logging.LevelError,
		},
		{
			name:         "deadline exceeded status",
			call:         unaryCall,
			handlerErr:   status.Error(codes.DeadlineExceeded, "x"),
			wantMethod:   unaryMethod,
			wantCode:     codes.DeadlineExceeded,
			wantStatus:   "DEADLINE_EXCEEDED",
			wantSeverity: logging.LevelError,
		},
		{
			name:         "stream",
			call:         streamCall,
			handlerErr:   errors.NotFound("file 7 not found"),
			wantMethod:   streamMethod,
			wantCode:     codes.NotFound,
			wantStatus:   "NOT_FOUND",
			wantSeverity: logging.LevelInfo,
			wantErr:      "file 7 not found",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &testService{
				unaryCall: func(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
					if tt.handlerErr != nil {
						return nil, tt.handlerErr
					}

					return &testgrpc.SimpleResponse{}, nil
				},
				streamingOutputCall: func(_ *testgrpc.StreamingOutputCallRequest, stream grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
					if tt.handlerErr != nil {
						return tt.handlerErr
					}

					return stream.Send(&testgrpc.StreamingOutputCallResponse{})
				},
			}
			rec := logtest.NewRecorder()
			_, conn := startServer(t, svc, Config{}, debugLogger(rec))
			rec.Reset()

			err := tt.call(t.Context(), testgrpc.NewTestServiceClient(conn))
			require.Equal(t, tt.wantCode, status.Code(err), "error: %v", err)

			records := componentRecords(rec)
			require.Len(t, records, 1)
			r := records[0]
			assert.Equal(t, "grpc call", r.Body().AsString())
			assert.Equal(t, tt.wantSeverity.Severity(), r.Severity())
			assert.Equal(t, strings.TrimPrefix(tt.wantMethod, "/"), recordAttr(r, semconv.RPCMethodKey).AsString())
			assert.Equal(t, tt.wantStatus, recordAttr(r, semconv.RPCResponseStatusCodeKey).AsString())
			assert.Equal(t, attribute.INT64, recordAttr(r, "duration").Type())

			if tt.wantErr != "" {
				assert.Contains(t, recordAttr(r, "error").String(), tt.wantErr)
			}
		})
	}
}

func TestLoggingInterceptor_TraceID(t *testing.T) {
	const traceID = "0af7651916cd43dd8448eb211c80319c"

	recordSpans(t)

	rec := logtest.NewRecorder()
	_, conn := startServer(t, &testService{}, Config{}, debugLogger(rec))
	rec.Reset()

	ctx := metadata.AppendToOutgoingContext(t.Context(), "traceparent", "00-"+traceID+"-b7ad6b7169203331-01")
	require.NoError(t, unaryCall(ctx, testgrpc.NewTestServiceClient(conn)))

	records := componentRecords(rec)
	require.Len(t, records, 1)
	require.Equal(t, traceID, trace.SpanContextFromContext(records[0].Context).TraceID().String())
}

func debugLogger(rec *logtest.Recorder) Option {
	return WithLogger(logging.New(logging.WithProvider(rec), logging.WithLevel(logging.LevelDebug)))
}

func componentRecords(rec *logtest.Recorder) []logtest.Record {
	var out []logtest.Record

	for _, r := range rec.Records() {
		if r.Scope.Name == string(Component) {
			out = append(out, r)
		}
	}

	return out
}

func recordAttr(r logtest.Record, key attribute.Key) attribute.Value {
	for _, kv := range r.Attributes() {
		if kv.Key == key {
			return kv.Value
		}
	}

	return attribute.Value{}
}
