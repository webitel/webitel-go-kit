package ratelimit

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// // GrpcAddress [Value]
// func GrpcRemoteIP(ctx context.Context) (ip netip.Addr, ok bool) {
// 	peer, _ := peer.FromContext(ctx)
// 	if peer == nil {
// 		return // netip.Addr{}, false
// 	}
// 	switch addr := peer.Addr.(type) {
// 	case *net.IPAddr:
// 		{
// 			ip, ok = netip.AddrFromSlice(addr.IP)
// 		}
// 	case *net.TCPAddr:
// 		{
// 			ip, ok = netip.AddrFromSlice(addr.IP)
// 		}
// 	case *net.UDPAddr:
// 		{
// 			ip, ok = netip.AddrFromSlice(addr.IP)
// 		}
// 	case *net.UnixAddr:
// 	}
// 	return // ip, ok
// }

func GrpcUnaryServerInterceptor(front Handler) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, args any, grpc *grpc.UnaryServerInfo, invoke grpc.UnaryHandler) (resp any, err error) {

		http, err := http.NewRequestWithContext(
			ctx, http.MethodPost, grpc.FullMethod,
			http.NoBody,
		)
		// emit.RequestURI =
		// emit.RemoteAddr =

		// emit.TLS = ???
		http.Proto = "HTTP/2.0"
		http.ProtoMajor = 2
		http.ProtoMinor = 0

		head, _ := metadata.FromIncomingContext(ctx)
		for h, vs := range head {
			switch h {
			case ":authority":
				http.Host = vs[0]
				continue // for ..
			}
			for _, v := range vs {
				http.Header.Add(h, v)
			}
		}

		req := NewRequest(
			ctx, func(req *Request) {
				req.Http = http
			},
		)

		status, err := front.LimitRequest(&req)
		if err != nil {
			// // Bad Gateway ; [front] error !
			// return nil, errors.BadGateway(
			// 	errors.Message(err.Error()),
			// )
		}

		// if !status.OK() {}

		if err := GrpcResponse(ctx, status); err != nil {
			return nil, err
		}

		// Not Affected / Allow[ed] / Passthrough ..
		return invoke(ctx, args)
	}
}

// forbiddenError is [ErrForbidden] that a gRPC server sends as PermissionDenied
// with the API Gateway body.
type forbiddenError struct{}

// Error returns the message of [ErrForbidden].
func (forbiddenError) Error() string {
	return ErrForbidden.Error()
}

// Unwrap returns [ErrForbidden].
func (forbiddenError) Unwrap() error {
	return ErrForbidden
}

// GRPCStatus returns the gateway status of [ErrForbidden].
func (forbiddenError) GRPCStatus() *status.Status {
	return errors.Status(errors.Code(ErrForbidden), errors.ID(ErrForbidden), ErrForbidden.Error())
}

// grpcRetryPushbackMS is the trailer (gRFC A6) that tells the client how long
// to wait before the next attempt, in milliseconds.
const grpcRetryPushbackMS = "grpc-retry-pushback-ms"

// GrpcResponse reports the rate-limit status of a call. The limits go to the
// response trailers, so a rejected call stays a Trailers-Only response.
func GrpcResponse(ctx context.Context, res *Status) error {
	if res == nil {
		return nil
	}

	if res.Limit == 0 {
		if res.Allowed > 0 {
			return nil
		}
		return forbiddenError{}
	}

	trailer := make([]string, 0, 5*2)
	add := func(key string, value int64) {
		if value == 0 {
			return
		}
		trailer = append(trailer, key, strconv.FormatInt(value, 10))
	}

	add(H2LimitQuota, int64(res.Limit))
	add(H2LimitRemaining, int64(res.Remaining))
	add(H2LimitResetAfter, MinSeconds(res.ResetAfter))

	if !res.OK() {
		add(H2RetryAfter, MinSeconds(res.RetryAfter))
		if 0 < res.RetryAfter && res.RetryAfter <= time.Second {
			add(grpcRetryPushbackMS, int64((res.RetryAfter+time.Millisecond-1)/time.Millisecond))
		}
	}

	if len(trailer) > 0 {
		if err := grpc.SetTrailer(ctx, metadata.Pairs(trailer...)); err != nil {
			return fmt.Errorf("ratelimit: set trailer: %w", err)
		}
	}

	return res.Err()
}
