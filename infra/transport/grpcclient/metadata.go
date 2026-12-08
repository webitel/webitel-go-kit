package grpcclient

import (
	"context"
	"slices"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// forwardHeaders copies the named incoming metadata to the outgoing one,
// keeping the values the caller already set there.
func forwardHeaders(ctx context.Context, keys []string) context.Context {
	var (
		out     metadata.MD
		outRead bool
		kv      []string
	)

	for _, k := range keys {
		vals := metadata.ValueFromIncomingContext(ctx, k)
		if len(vals) == 0 {
			continue
		}

		if !outRead {
			out, _ = metadata.FromOutgoingContext(ctx)
			outRead = true
		}

		if len(out.Get(k)) > 0 {
			continue
		}

		for _, v := range vals {
			kv = append(kv, k, v)
		}
	}

	if len(kv) == 0 {
		return ctx
	}

	return metadata.AppendToOutgoingContext(ctx, kv...)
}

func unaryForward(names []string) grpc.UnaryClientInterceptor {
	keys := forwardKeys(names)

	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return invoker(forwardHeaders(ctx, keys), method, req, reply, cc, opts...)
	}
}

func streamForward(names []string) grpc.StreamClientInterceptor {
	keys := forwardKeys(names)

	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return streamer(forwardHeaders(ctx, keys), desc, cc, method, opts...)
	}
}

func unaryHeaders(kv []string) grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return invoker(metadata.AppendToOutgoingContext(ctx, kv...), method, req, reply, cc, opts...)
	}
}

func streamHeaders(kv []string) grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return streamer(metadata.AppendToOutgoingContext(ctx, kv...), desc, cc, method, opts...)
	}
}

// forwardKeys returns names lowercased, without duplicates.
func forwardKeys(names []string) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if k := strings.ToLower(n); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}

	return out
}
