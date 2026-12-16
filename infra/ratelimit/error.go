package ratelimit

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

var (
	// ErrForbidden is returned when the request is denied for all.
	ErrForbidden error = errors.New(
		"service: forbidden request",
		errors.WithCode(codes.PermissionDenied),
		errors.WithID("ratelimit.forbidden"),
	)
	// ErrFloodWait is returned when the rate limit is exceeded.
	ErrFloodWait error = errors.New(
		"service: too many requests",
		errors.WithCode(codes.ResourceExhausted),
		errors.WithID("ratelimit.flood_wait"),
	)
)

// Error of Rate-Limit status
type Error struct {
	res Status
}

func (e *Error) Status() Status {
	return e.res
}

func (e *Error) Error() string {
	return ErrFloodWait.Error()
}

func (e *Error) Unwrap() error {
	return ErrFloodWait
}

func (e *Error) GRPCStatus() *status.Status {
	return errors.Status(errors.Code(ErrFloodWait), errors.ID(ErrFloodWait), ErrFloodWait.Error())
}
