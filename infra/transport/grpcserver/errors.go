package grpcserver

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/errmap"
)

// Error returns the status message, so err does not leak when an outer
// interceptor wraps statusError.
type statusError struct {
	st  *status.Status
	err error
}

func (e *statusError) GRPCStatus() *status.Status { return e.st }

func (e *statusError) Unwrap() error { return e.err }

func (e *statusError) Error() string { return e.st.Message() }

type attributer interface {
	attributes() []attribute.KeyValue
}

func errorAttributes(err error) []attribute.KeyValue {
	var a attributer
	if errors.As(err, &a) {
		return a.attributes()
	}

	return nil
}

func unaryErrors(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	resp, err := handler(ctx, req)
	if err != nil {
		return nil, toStatusError(ctx, err)
	}

	return resp, nil
}

func streamErrors(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if err := handler(srv, ss); err != nil {
		return toStatusError(ss.Context(), err)
	}

	return nil
}

func toStatusError(ctx context.Context, err error) error {
	trace.SpanFromContext(ctx).RecordError(err, trace.WithAttributes(errorAttributes(err)...))

	return &statusError{st: errmap.Status(err), err: err}
}
