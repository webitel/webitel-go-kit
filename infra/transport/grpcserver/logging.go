package grpcserver

import (
	"context"
	"errors"
	"time"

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

// logCall writes the record of a finished call: Debug for OK, Error for
// server codes, Info for the rest. The error is the one the handler
// returned, not the status the client receives.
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

	fields := []logging.Field{
		logging.Str("grpc.method", method),
		logging.Str("grpc.status", code.String()),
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
