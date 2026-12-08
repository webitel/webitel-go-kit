package grpcserver

import (
	"context"
	"strings"

	"buf.build/go/protovalidate"
	"go.opentelemetry.io/otel/attribute"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

// violationsError is the detail of a failed request validation.
type violationsError struct {
	detail  string
	ruleIDs []string
}

func (e *violationsError) Error() string { return e.detail }

func (e *violationsError) attributes() []attribute.KeyValue {
	return []attribute.KeyValue{attribute.StringSlice("validation.rule_ids", e.ruleIDs)}
}

// violationsDetail joins the violations as "<field path>: <message>" with
// "; " and returns their rule IDs.
func violationsDetail(err *protovalidate.ValidationError) (detail string, ruleIDs []string) {
	parts := make([]string, 0, len(err.Violations))

	ruleIDs = make([]string, 0, len(err.Violations))
	for _, v := range err.Violations {
		msg := v.Proto.GetMessage()
		if path := protovalidate.FieldPathString(v.Proto.GetField()); path != "" {
			msg = path + ": " + msg
		}

		parts = append(parts, msg)
		ruleIDs = append(ruleIDs, v.Proto.GetRuleId())
	}

	return strings.Join(parts, "; "), ruleIDs
}

// validationError maps an error of [protovalidate.Validator.Validate]:
// violations are InvalidArgument, anything else is a bug of the service.
func validationError(err error) error {
	var verr *protovalidate.ValidationError
	if errors.As(err, &verr) {
		detail, ruleIDs := violationsDetail(verr)

		return errors.Wrap(&violationsError{detail: detail, ruleIDs: ruleIDs},
			errors.WithCode(codes.InvalidArgument), errors.WithID(IDBadArgs))
	}

	return errors.Wrap(err, errors.WithCode(codes.Internal))
}

// validate checks msg; a value that is not a [proto.Message] passes.
func validate(v protovalidate.Validator, msg any) error {
	m, ok := msg.(proto.Message)
	if !ok {
		return nil
	}

	if err := v.Validate(m); err != nil {
		return validationError(err)
	}

	return nil
}

// validationInterceptors returns the interceptors that validate the request
// of unary calls and every message of streams.
func (s *Server) validationInterceptors() (grpc.UnaryServerInterceptor, grpc.StreamServerInterceptor) {
	v := s.validator
	unary := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := validate(v, req); err != nil {
			return nil, err
		}

		return handler(ctx, req)
	}
	stream := func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return handler(srv, &validatingStream{ServerStream: ss, v: v})
	}

	return unary, stream
}

// validatingStream validates each received message.
type validatingStream struct {
	grpc.ServerStream

	v protovalidate.Validator
}

func (s *validatingStream) RecvMsg(m any) error {
	if err := s.ServerStream.RecvMsg(m); err != nil {
		return err
	}

	return validate(s.v, m)
}
