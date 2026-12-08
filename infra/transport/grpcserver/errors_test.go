package grpcserver

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

func TestErrorsInterceptor(t *testing.T) {
	const internalMsg = `{"id":"api.process.internal","detail":"internal error","code":500,"status":"Internal Server Error"}`
	pqErr := func() error {
		return errors.Wrap(stderrors.New("pq: relation users does not exist"), errors.WithCode(codes.Internal))
	}

	tests := []struct {
		name      string
		method    string
		svc       *testService
		call      func(context.Context, testgrpc.TestServiceClient) error
		wantCode  codes.Code
		wantMsg   string
		wantEvent string // text of the exception event on the server span
	}{
		{
			name:   "client code",
			method: "UnaryCall",
			svc: &testService{
				unaryCall: func(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
					return nil, errors.NotFound("file 7 not found", errors.WithID("storage.file.not_found"))
				},
			},
			call:      unaryCall,
			wantCode:  codes.NotFound,
			wantMsg:   `{"id":"storage.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}`,
			wantEvent: "file 7 not found",
		},
		{
			name:   "server code",
			method: "UnaryCall",
			svc: &testService{
				unaryCall: func(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
					return nil, pqErr()
				},
			},
			call:      unaryCall,
			wantCode:  codes.Internal,
			wantMsg:   internalMsg,
			wantEvent: "relation",
		},
		{
			name:   "server code in stream",
			method: "StreamingOutputCall",
			svc: &testService{
				streamingOutputCall: func(*testgrpc.StreamingOutputCallRequest, grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
					return pqErr()
				},
			},
			call:      streamCall,
			wantCode:  codes.Internal,
			wantMsg:   internalMsg,
			wantEvent: "relation",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := recordSpans(t)
			_, conn := startServer(t, tt.svc, Config{})

			err := tt.call(t.Context(), testgrpc.NewTestServiceClient(conn))
			st := status.Convert(err)
			require.Equal(t, tt.wantCode, st.Code(), "error: %v", err)
			require.JSONEq(t, tt.wantMsg, st.Message())

			require.True(t, hasException(serverSpan(t, exp, tt.method), tt.wantEvent),
				"no exception event with %q", tt.wantEvent)
		})
	}
}

// unaryCall calls UnaryCall and returns its error.
func unaryCall(ctx context.Context, c testgrpc.TestServiceClient) error {
	_, err := c.UnaryCall(ctx, &testgrpc.SimpleRequest{})
	return err
}

// streamCall calls StreamingOutputCall and returns the error of the first
// receive.
func streamCall(ctx context.Context, c testgrpc.TestServiceClient) error {
	stream, err := c.StreamingOutputCall(ctx, &testgrpc.StreamingOutputCallRequest{})
	if err != nil {
		return err
	}
	_, err = stream.Recv()
	return err
}

// hasException reports whether span has an exception event whose message
// contains text.
func hasException(span tracetest.SpanStub, text string) bool {
	for _, ev := range span.Events {
		if ev.Name != semconv.ExceptionEventName {
			continue
		}
		for _, kv := range ev.Attributes {
			if kv.Key == semconv.ExceptionMessageKey && strings.Contains(kv.Value.AsString(), text) {
				return true
			}
		}
	}
	return false
}
