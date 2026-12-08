// Package errmap maps handler errors to gRPC statuses in the API Gateway format.
package errmap

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

// Default error IDs.
const (
	IDCanceled           = "api.process.canceled"
	IDUnknown            = "api.process.unknown"
	IDBadArgs            = "api.process.bad_args"
	IDDeadlineExceeded   = "api.process.deadline_exceeded"
	IDNotFound           = "api.process.not_found"
	IDAlreadyExists      = "api.process.already_exists"
	IDUnauthorized       = "api.process.unauthorized"
	IDResourceExhausted  = "api.process.resource_exhausted"
	IDFailedPrecondition = "api.process.failed_precondition"
	IDAborted            = "api.process.aborted"
	IDOutOfRange         = "api.process.out_of_range"
	IDUnimplemented      = "api.process.unimplemented"
	IDInternal           = "api.process.internal"
	IDUnavailable        = "api.process.unavailable"
	IDDataLoss           = "api.process.data_loss"
	IDUnauthenticated    = "api.process.unauthenticated"
	IDPanic              = "api.process.panic"
)

// Status returns the status the client receives for err.
//
// The detail of an error with a server code is replaced by a generic text,
// so SQL, driver and downstream errors do not leak. The ID is kept.
func Status(err error) *status.Status {
	var (
		code   codes.Code
		id     string
		detail string
		st     = grpcStatus(err)
	)

	switch {
	case hasCode(err):
		code, id, detail = errors.Code(err), errors.ID(err), err.Error()
	case st != nil:
		e := errors.FromStatus(st)
		code, id, detail = errors.Code(e), errors.ID(e), e.Error()
	case errors.Is(err, context.Canceled):
		code, detail = codes.Canceled, generic(codes.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		code, detail = codes.DeadlineExceeded, generic(codes.DeadlineExceeded)
	default:
		code, detail = codes.Internal, generic(codes.Internal)
	}

	if code == codes.OK {
		code = codes.Internal
	}

	if id == "" {
		id = DefaultID(code)
	}

	if IsServerCode(code) {
		detail = generic(code)
	}

	return errors.Status(code, id, detail)
}

// IsServerCode reports whether c is a server-side code: its detail is not
// sent to the client.
func IsServerCode(c codes.Code) bool {
	switch c {
	case codes.Unknown, codes.Internal, codes.Unavailable,
		codes.DataLoss, codes.Unimplemented, codes.DeadlineExceeded:
		return true
	case codes.OK, codes.Canceled, codes.InvalidArgument, codes.NotFound, codes.AlreadyExists,
		codes.PermissionDenied, codes.ResourceExhausted, codes.FailedPrecondition, codes.Aborted,
		codes.OutOfRange, codes.Unauthenticated:
		return false
	default:
		return false
	}
}

// DefaultID returns the error ID used for c when the error has none.
func DefaultID(c codes.Code) string {
	switch c {
	case codes.Canceled:
		return IDCanceled
	case codes.Unknown:
		return IDUnknown
	case codes.InvalidArgument:
		return IDBadArgs
	case codes.DeadlineExceeded:
		return IDDeadlineExceeded
	case codes.NotFound:
		return IDNotFound
	case codes.AlreadyExists:
		return IDAlreadyExists
	case codes.PermissionDenied:
		return IDUnauthorized
	case codes.ResourceExhausted:
		return IDResourceExhausted
	case codes.FailedPrecondition:
		return IDFailedPrecondition
	case codes.Aborted:
		return IDAborted
	case codes.OutOfRange:
		return IDOutOfRange
	case codes.Unimplemented:
		return IDUnimplemented
	case codes.Unavailable:
		return IDUnavailable
	case codes.DataLoss:
		return IDDataLoss
	case codes.Unauthenticated:
		return IDUnauthenticated
	case codes.OK, codes.Internal:
		return IDInternal
	default:
		return IDInternal
	}
}

// grpcStatus returns the non-OK status carried by err, or nil.
func grpcStatus(err error) *status.Status {
	var gs interface{ GRPCStatus() *status.Status }
	if !errors.As(err, &gs) {
		return nil
	}

	if st := gs.GRPCStatus(); st != nil && st.Code() != codes.OK {
		return st
	}

	return nil
}

func hasCode(err error) bool {
	_, ok := errors.Lookup(err, errors.ErrKeyCode)

	return ok
}

func generic(c codes.Code) string {
	switch c {
	case codes.Canceled:
		return "request canceled"
	case codes.DeadlineExceeded:
		return "deadline exceeded"
	case codes.Unimplemented:
		return "method not implemented"
	case codes.Unavailable:
		return "service unavailable"
	case codes.OK, codes.Unknown, codes.InvalidArgument, codes.NotFound, codes.AlreadyExists,
		codes.PermissionDenied, codes.ResourceExhausted, codes.FailedPrecondition, codes.Aborted,
		codes.OutOfRange, codes.Internal, codes.DataLoss, codes.Unauthenticated:
		return "internal error"
	default:
		return "internal error"
	}
}
