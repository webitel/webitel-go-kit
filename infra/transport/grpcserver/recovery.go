package grpcserver

import (
	"context"
	"fmt"
	"runtime/debug"

	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

// panicError is a recovered panic with the stack of the goroutine that
// panicked.
type panicError struct {
	value any
	stack []byte
}

func (e *panicError) Error() string { return fmt.Sprintf("panic: %v", e.value) }

func (e *panicError) attributes() []attribute.KeyValue {
	return []attribute.KeyValue{semconv.ExceptionStacktrace(string(e.stack))}
}

func unaryRecovery(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if v := recover(); v != nil {
			resp, err = nil, recovered(v)
		}
	}()

	return handler(ctx, req)
}

func streamRecovery(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = recovered(v)
		}
	}()

	return handler(srv, ss)
}

// recovered returns the error for the panic value v. Call it from the
// deferred function, so the stack includes the frames that panicked.
func recovered(v any) error {
	return errors.Wrap(&panicError{value: v, stack: debug.Stack()},
		errors.WithCode(codes.Internal), errors.WithID(IDPanic))
}
