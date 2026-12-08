package grpcserver

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/logging"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/errmap"
)

func (s *Server) unaryLogging(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	start := time.Now()
	resp, err := handler(ctx, req)
	s.logCall(ctx, info.FullMethod, err, time.Since(start))

	return resp, err
}

func (s *Server) streamLogging(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	start := time.Now()
	err := handler(srv, ss)
	s.logCall(ss.Context(), info.FullMethod, err, time.Since(start))

	return err
}

func (s *Server) logCall(ctx context.Context, method string, err error, d time.Duration) {
	code := status.Code(err)
	lvl := logging.LevelInfo

	switch {
	case code == codes.OK:
		lvl = logging.LevelDebug
	case errmap.IsServerCode(code):
		lvl = logging.LevelError
	}

	if !s.log.Enabled(ctx, lvl) {
		return
	}

	// As otelgrpc, rpc.method has no leading slash and is left out for a malformed method.
	var attrs []attribute.KeyValue
	if name, ok := strings.CutPrefix(method, "/"); ok {
		attrs = append(attrs, semconv.RPCMethod(name))
	}

	attrs = append(attrs, semconv.RPCResponseStatusCode(canonicalString(code)))

	fields := []logging.Field{
		logging.KV(attrs...),
		logging.Dur("duration", d),
	}

	if err != nil {
		var se *statusError
		if errors.As(err, &se) {
			err = se.err
		}

		fields = append(fields, logging.Err(err), logging.KV(errorAttributes(err)...))
	}

	s.log.Log(ctx, lvl, "grpc call", fields...)
}

// Copied from otelgrpc v0.72.0 stats_handler.go.
func canonicalString(code codes.Code) string {
	switch code {
	case codes.OK:
		return "OK"
	case codes.Canceled:
		return "CANCELLED" //nolint:misspell // canonical gRPC code name
	case codes.Unknown:
		return "UNKNOWN"
	case codes.InvalidArgument:
		return "INVALID_ARGUMENT"
	case codes.DeadlineExceeded:
		return "DEADLINE_EXCEEDED"
	case codes.NotFound:
		return "NOT_FOUND"
	case codes.AlreadyExists:
		return "ALREADY_EXISTS"
	case codes.PermissionDenied:
		return "PERMISSION_DENIED"
	case codes.ResourceExhausted:
		return "RESOURCE_EXHAUSTED"
	case codes.FailedPrecondition:
		return "FAILED_PRECONDITION"
	case codes.Aborted:
		return "ABORTED"
	case codes.OutOfRange:
		return "OUT_OF_RANGE"
	case codes.Unimplemented:
		return "UNIMPLEMENTED"
	case codes.Internal:
		return "INTERNAL"
	case codes.Unavailable:
		return "UNAVAILABLE"
	case codes.DataLoss:
		return "DATA_LOSS"
	case codes.Unauthenticated:
		return "UNAUTHENTICATED"
	default:
		return "CODE(" + strconv.FormatInt(int64(code), 10) + ")"
	}
}
