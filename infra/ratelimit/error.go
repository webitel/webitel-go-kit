package ratelimit

import (
	"github.com/webitel/webitel-go-kit/pkg/errors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	// ErrForbidden is returned when the request is denied for all.
	ErrForbidden error = errors.New(
		"service: forbidden request",
		errors.WithCode(codes.PermissionDenied),
		errors.WithID("FORBIDDEN"),
	)
	// ErrFloodWait is returned when the rate limit is exceeded.
	ErrFloodWait error = errors.New(
		"service: too many requests",
		errors.WithCode(codes.ResourceExhausted),
		errors.WithID("FLOOD_WAIT"),
	)
)

// Error of Rate-Limit status
type Error struct {
	res Status
}

// Status returns the associated Rate-Limit status.
func (e *Error) Status() Status {
	return e.res
}

// Error returns the message of [ErrFloodWait].
func (e *Error) Error() string {
	return ErrFloodWait.Error()
}

// Unwrap returns [ErrFloodWait].
func (e *Error) Unwrap() error {
	return ErrFloodWait
}

// GRPCStatus returns the gateway status of [ErrFloodWait].
func (e *Error) GRPCStatus() *status.Status {
	return errors.Status(errors.Code(ErrFloodWait), errors.ID(ErrFloodWait), ErrFloodWait.Error())
}
