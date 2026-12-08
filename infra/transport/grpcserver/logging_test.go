package grpcserver

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"google.golang.org/grpc/codes"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"
)

func TestLoggingInterceptor(t *testing.T) {
	tests := []struct {
		name         string
		handlerErr   error
		wantCode     codes.Code
		wantSeverity logging.Level
		wantErr      string // text in the error attribute
	}{
		{
			name:         "ok",
			wantCode:     codes.OK,
			wantSeverity: logging.LevelDebug,
		},
		{
			name:         "client code",
			handlerErr:   errors.NotFound("file 7 not found"),
			wantCode:     codes.NotFound,
			wantSeverity: logging.LevelInfo,
			wantErr:      "file 7 not found",
		},
		{
			name:         "internal",
			handlerErr:   errors.Internal("pq: relation users does not exist"),
			wantCode:     codes.Internal,
			wantSeverity: logging.LevelError,
			wantErr:      "pq: relation",
		},
		{
			name:         "unavailable status",
			handlerErr:   status.Error(codes.Unavailable, "x"),
			wantCode:     codes.Unavailable,
			wantSeverity: logging.LevelError,
		},
		{
			name:         "deadline exceeded status",
			handlerErr:   status.Error(codes.DeadlineExceeded, "x"),
			wantCode:     codes.DeadlineExceeded,
			wantSeverity: logging.LevelError,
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
			}
			rec := logtest.NewRecorder()
			_, conn := startServer(t, svc, Config{}, debugLogger(rec))
			rec.Reset()

			err := unaryCall(t.Context(), testgrpc.NewTestServiceClient(conn))
			require.Equal(t, tt.wantCode, status.Code(err), "error: %v", err)

			records := componentRecords(rec)
			require.Len(t, records, 1)
			r := records[0]
			assert.Equal(t, "grpc call", r.Body().AsString())
			assert.Equal(t, tt.wantSeverity.Severity(), r.Severity())
			assert.Equal(t, "/grpc.testing.TestService/UnaryCall", recordAttr(r, "grpc.method").AsString())
			assert.Equal(t, tt.wantCode.String(), recordAttr(r, "grpc.status").AsString())
			assert.Equal(t, attribute.INT64, recordAttr(r, "duration").Type())
			if tt.wantErr != "" {
				assert.Contains(t, recordAttr(r, "error").Emit(), tt.wantErr)
			}
		})
	}
}

// debugLogger logs records of every level to rec.
func debugLogger(rec *logtest.Recorder) Option {
	return WithLogger(logging.New(logging.WithProvider(rec), logging.WithLevel(logging.LevelDebug)))
}

// componentRecords returns the records rec got from the server logger.
func componentRecords(rec *logtest.Recorder) []logtest.Record {
	var out []logtest.Record
	for _, r := range rec.Records() {
		if r.Scope.Name == string(Component) {
			out = append(out, r)
		}
	}
	return out
}

// recordAttr returns the value of the attribute key of r; it is empty when r
// has none.
func recordAttr(r logtest.Record, key attribute.Key) attribute.Value {
	for _, kv := range r.Attributes() {
		if kv.Key == key {
			return kv.Value
		}
	}
	return attribute.Value{}
}
