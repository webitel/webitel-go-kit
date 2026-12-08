package ratelimit

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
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

// forbiddenError gives [ErrForbidden] a GRPCStatus, which pkg/errors errors lack.
type forbiddenError struct{}

func (forbiddenError) Error() string {
	return ErrForbidden.Error()
}

func (forbiddenError) Unwrap() error {
	return ErrForbidden
}

func (forbiddenError) GRPCStatus() *status.Status {
	return errors.Status(errors.Code(ErrForbidden), errors.ID(ErrForbidden), ErrForbidden.Error())
}

const grpcRetryPushbackMS = "grpc-retry-pushback-ms"

// GrpcResponse sets the rate-limit trailers and returns the error to reject the call with, if any.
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
		// The trailers are informational, so a failure to set them is ignored.
		_ = grpc.SetTrailer(ctx, metadata.Pairs(trailer...))
	}

	return res.Err()
}
