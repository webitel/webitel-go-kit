package grpcserver

import "github.com/webitel/webitel-go-kit/infra/transport/internal/errmap"

// Default error IDs. The client receives the ID of the code when the error
// has none, and IDPanic when a handler panics.
const (
	IDCanceled           = errmap.IDCanceled
	IDUnknown            = errmap.IDUnknown
	IDBadArgs            = errmap.IDBadArgs
	IDDeadlineExceeded   = errmap.IDDeadlineExceeded
	IDNotFound           = errmap.IDNotFound
	IDAlreadyExists      = errmap.IDAlreadyExists
	IDUnauthorized       = errmap.IDUnauthorized
	IDResourceExhausted  = errmap.IDResourceExhausted
	IDFailedPrecondition = errmap.IDFailedPrecondition
	IDAborted            = errmap.IDAborted
	IDOutOfRange         = errmap.IDOutOfRange
	IDUnimplemented      = errmap.IDUnimplemented
	IDInternal           = errmap.IDInternal
	IDUnavailable        = errmap.IDUnavailable
	IDDataLoss           = errmap.IDDataLoss
	IDUnauthenticated    = errmap.IDUnauthenticated
	IDPanic              = errmap.IDPanic
)
