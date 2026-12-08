package interceptors

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type rpcError struct {
	Id     string `json:"id"`
	Detail string `json:"detail"`
	Code   int32  `json:"code"`
	Status string `json:"status"`
}

func UnaryServerErrorInterceptor() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		resp, err = handler(ctx, req)
		if err != nil {
			return nil, logAndReturnGRPCError(ctx, err, info)
		}
		return resp, nil
	}
}

func logAndReturnGRPCError(ctx context.Context, err error, info *grpc.UnaryServerInfo) error {
	span := trace.SpanFromContext(ctx)
	span.RecordError(err)

	var (
		grpcCode codes.Code
		detail   = err.Error()
		httpCode int
		id       string

		passthrough error
	)

	if _, ok := errors.Lookup(err, errors.ErrKeyCode); ok {
		grpcCode = errors.Code(err)
	} else if st, ok := status.FromError(err); ok {
		var gs interface{ GRPCStatus() *status.Status }
		if errors.As(err, &gs) {
			inner := gs.GRPCStatus()
			var body rpcError
			if json.Unmarshal([]byte(inner.Message()), &body) == nil && body.Id != "" && (body.Code != 0 || body.Status != "") {
				passthrough = inner.Err()
			}
		}
		grpcCode = st.Code()
		detail = st.Message()
	} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		grpcCode = status.FromContextError(err).Code()
	} else {
		grpcCode = codes.Internal
	}

	logHandlerError(ctx, grpcCode, info.FullMethod, err)

	if passthrough != nil {
		return passthrough
	}

	httpCode = httpStatusFromCode(grpcCode)
	switch grpcCode {
	case codes.Unauthenticated:
		id = "api.process.unauthenticated"
	case codes.PermissionDenied:
		id = "api.process.unauthorized"
	case codes.NotFound:
		id = "api.process.not_found"
	case codes.Aborted, codes.InvalidArgument, codes.AlreadyExists:
		id = "api.process.bad_args"
	default:
		id = "api.process.internal"
	}

	grpcErr := &rpcError{
		Id:     id,
		Detail: detail,
		Code:   int32(httpCode),
		Status: httpStatusText(httpCode),
	}

	marshaledErr, _ := json.Marshal(grpcErr)
	return status.Error(grpcCode, string(marshaledErr))
}

const statusClientClosedRequest = 499

func httpStatusText(code int) string {
	if code == statusClientClosedRequest {
		return "Client Closed Request"
	}
	return http.StatusText(code)
}

// httpStatusFromCode mirrors the grpc-gateway gRPC to HTTP status mapping.
func httpStatusFromCode(code codes.Code) int {
	switch code {
	case codes.OK:
		return http.StatusOK
	case codes.Canceled:
		return statusClientClosedRequest
	case codes.InvalidArgument, codes.FailedPrecondition, codes.OutOfRange:
		return http.StatusBadRequest
	case codes.DeadlineExceeded:
		return http.StatusGatewayTimeout
	case codes.NotFound:
		return http.StatusNotFound
	case codes.AlreadyExists, codes.Aborted:
		return http.StatusConflict
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.Unauthenticated:
		return http.StatusUnauthorized
	case codes.ResourceExhausted:
		return http.StatusTooManyRequests
	case codes.Unimplemented:
		return http.StatusNotImplemented
	case codes.Unavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func logHandlerError(ctx context.Context, code codes.Code, method string, err error) {
	msg := fmt.Sprintf("method %s, error: %v", method, errors.Details(err))

	switch code {
	case codes.Unknown, codes.Internal, codes.Unavailable, codes.DataLoss, codes.Unimplemented, codes.DeadlineExceeded:
		slog.ErrorContext(ctx, msg)
	default:
		slog.WarnContext(ctx, msg)
	}
}
