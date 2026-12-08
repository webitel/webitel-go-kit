package grpcclient

import (
	"context"
	"time"

	"google.golang.org/grpc"
)

// unaryTimeout bounds a call that has no deadline. A stream has none: it
// may live as long as the caller keeps it.
func unaryTimeout(d time.Duration) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc

			ctx, cancel = context.WithTimeout(ctx, d)
			defer cancel()
		}

		return invoker(ctx, method, req, reply, cc, opts...)
	}
}
