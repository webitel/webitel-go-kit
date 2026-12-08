package interceptors

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/webitel/webitel-go-kit/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestUnaryServerErrorInterceptor(t *testing.T) {
	const gatewayJSON = `{"id":"storage.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}`

	tests := []struct {
		name        string
		err         error
		wantCode    codes.Code
		wantBody    rpcError
		wantMessage string
	}{
		{
			name:     "pkg errors with code",
			err:      errors.InvalidArgument("name is required"),
			wantCode: codes.InvalidArgument,
			wantBody: rpcError{Id: "api.process.bad_args", Detail: "name is required", Code: 400, Status: "Bad Request"},
		},
		{
			name:     "plain error",
			err:      errors.New("test error"),
			wantCode: codes.Internal,
			wantBody: rpcError{Id: "api.process.internal", Detail: "test error", Code: 500, Status: "Internal Server Error"},
		},
		{
			name:     "status invalid argument",
			err:      status.Error(codes.InvalidArgument, "name: value is required"),
			wantCode: codes.InvalidArgument,
			wantBody: rpcError{Id: "api.process.bad_args", Detail: "name: value is required", Code: 400, Status: "Bad Request"},
		},
		{
			name:     "status not found",
			err:      status.Error(codes.NotFound, "no row"),
			wantCode: codes.NotFound,
			wantBody: rpcError{Id: "api.process.not_found", Detail: "no row", Code: 404, Status: "Not Found"},
		},
		{
			name:     "wrapped status",
			err:      fmt.Errorf("get file: %w", status.Error(codes.NotFound, "no row")),
			wantCode: codes.NotFound,
			wantBody: rpcError{Id: "api.process.not_found", Detail: "get file: rpc error: code = NotFound desc = no row", Code: 404, Status: "Not Found"},
		},
		{
			name:     "codeless pkg error with status cause",
			err:      errors.New("save failed", errors.WithCause(status.Error(codes.NotFound, "no row"))),
			wantCode: codes.NotFound,
			wantBody: rpcError{Id: "api.process.not_found", Detail: "save failed", Code: 404, Status: "Not Found"},
		},
		{
			name:     "explicit code over status",
			err:      errors.Wrap(status.Error(codes.NotFound, "no row"), errors.WithCode(codes.Internal)),
			wantCode: codes.Internal,
			wantBody: rpcError{Id: "api.process.internal", Detail: "rpc error: code = NotFound desc = no row", Code: 500, Status: "Internal Server Error"},
		},
		{
			name:     "status outside table",
			err:      status.Error(codes.Unavailable, "storage down"),
			wantCode: codes.Unavailable,
			wantBody: rpcError{Id: "api.process.internal", Detail: "storage down", Code: 503, Status: "Service Unavailable"},
		},
		{
			name:     "context canceled",
			err:      context.Canceled,
			wantCode: codes.Canceled,
			wantBody: rpcError{Id: "api.process.internal", Detail: "context canceled", Code: 499, Status: "Client Closed Request"},
		},
		{
			name:     "context deadline exceeded",
			err:      fmt.Errorf("query: %w", context.DeadlineExceeded),
			wantCode: codes.DeadlineExceeded,
			wantBody: rpcError{Id: "api.process.internal", Detail: "query: context deadline exceeded", Code: 504, Status: "Gateway Timeout"},
		},
		{
			name:     "status already exists",
			err:      status.Error(codes.AlreadyExists, "dup"),
			wantCode: codes.AlreadyExists,
			wantBody: rpcError{Id: "api.process.bad_args", Detail: "dup", Code: 409, Status: "Conflict"},
		},
		{
			name:     "foreign JSON message",
			err:      status.Error(codes.NotFound, `{"id":"x","message":"y"}`),
			wantCode: codes.NotFound,
			wantBody: rpcError{Id: "api.process.not_found", Detail: `{"id":"x","message":"y"}`, Code: 404, Status: "Not Found"},
		},
		{
			name:        "gateway JSON status",
			err:         status.Error(codes.NotFound, gatewayJSON),
			wantCode:    codes.NotFound,
			wantMessage: gatewayJSON,
		},
		{
			name:        "wrapped gateway JSON status",
			err:         fmt.Errorf("get: %w", status.Error(codes.NotFound, gatewayJSON)),
			wantCode:    codes.NotFound,
			wantMessage: gatewayJSON,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := func(context.Context, any) (any, error) { return nil, tt.err }
			info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}

			_, gotErr := UnaryServerErrorInterceptor()(context.Background(), nil, info, handler)

			require.Error(t, gotErr)
			st := status.Convert(gotErr)
			assert.Equal(t, tt.wantCode, st.Code())
			if tt.wantMessage != "" {
				assert.Equal(t, tt.wantMessage, st.Message())
				return
			}
			var got rpcError
			require.NoError(t, json.Unmarshal([]byte(st.Message()), &got))
			assert.Equal(t, tt.wantBody, got)
		})
	}
}

func TestUnaryServerErrorInterceptorLogsOnce(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantLevel string
	}{
		{name: "client code", err: errors.InvalidArgument("name is required"), wantLevel: "WARN"},
		{name: "status client code", err: status.Error(codes.NotFound, "no row"), wantLevel: "WARN"},
		{name: "no code", err: errors.New("boom"), wantLevel: "ERROR"},
		{name: "status server code", err: status.Error(codes.Unavailable, "storage down"), wantLevel: "ERROR"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			prev := slog.Default()
			t.Cleanup(func() { slog.SetDefault(prev) })
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

			interceptor := UnaryServerErrorInterceptor()
			info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}
			_, err := interceptor(context.Background(), nil, info, func(context.Context, any) (any, error) {
				return nil, tt.err
			})
			require.Error(t, err)

			var records []map[string]any
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				var record map[string]any
				require.NoError(t, json.Unmarshal([]byte(line), &record))
				records = append(records, record)
			}

			require.Len(t, records, 1)
			assert.Equal(t, tt.wantLevel, records[0]["level"])
			assert.Contains(t, records[0]["msg"], "/test.Service/Method")
		})
	}
}
