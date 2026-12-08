package errmap

import (
	"context"
	stderrors "errors"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
)

const (
	notFoundJSON    = `{"id":"storage.file.not_found","detail":"no file","code":404,"status":"Not Found"}`
	unavailableJSON = `{"id":"storage.db.down","detail":"db is down","code":503,"status":"Service Unavailable"}`
)

type grpcStatusError struct{ st *status.Status }

func (grpcStatusError) Error() string { return "custom" }

func (e grpcStatusError) GRPCStatus() *status.Status { return e.st }

func TestStatus(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantCode   codes.Code
		wantID     string
		wantDetail string
	}{
		{
			name:       "pkg/errors client code with id",
			err:        errors.NotFound("file 7 not found", errors.WithID("storage.file.not_found")),
			wantCode:   codes.NotFound,
			wantID:     "storage.file.not_found",
			wantDetail: "file 7 not found",
		},
		{
			name:       "pkg/errors client code without id",
			err:        errors.InvalidArgument("bad name"),
			wantCode:   codes.InvalidArgument,
			wantID:     IDBadArgs,
			wantDetail: "bad name",
		},
		{
			name:       "pkg/errors server code hides text",
			err:        errors.Wrap(stderrors.New("pq: relation users does not exist"), errors.WithCode(codes.Internal)),
			wantCode:   codes.Internal,
			wantID:     IDInternal,
			wantDetail: "internal error",
		},
		{
			name:       "pkg/errors server code keeps id",
			err:        errors.Internal("tx failed", errors.WithID("cases.store.list")),
			wantCode:   codes.Internal,
			wantID:     "cases.store.list",
			wantDetail: "internal error",
		},
		{
			name:       "gateway JSON client code",
			err:        status.Error(codes.NotFound, notFoundJSON),
			wantCode:   codes.NotFound,
			wantID:     "storage.file.not_found",
			wantDetail: "no file",
		},
		{
			name:       "gateway JSON server code",
			err:        status.Error(codes.Unavailable, unavailableJSON),
			wantCode:   codes.Unavailable,
			wantID:     "storage.db.down",
			wantDetail: "service unavailable",
		},
		{
			name:       "gateway JSON with empty detail",
			err:        status.Error(codes.NotFound, `{"id":"storage.file.not_found","detail":"","code":404,"status":"Not Found"}`),
			wantCode:   codes.NotFound,
			wantID:     "storage.file.not_found",
			wantDetail: "storage.file.not_found",
		},
		{
			name:       "foreign JSON client code",
			err:        status.Error(codes.InvalidArgument, `{"id":"x","message":"y"}`),
			wantCode:   codes.InvalidArgument,
			wantID:     IDBadArgs,
			wantDetail: `{"id":"x","message":"y"}`,
		},
		{
			name:       "plain status client code",
			err:        status.Error(codes.InvalidArgument, "name: value is required"),
			wantCode:   codes.InvalidArgument,
			wantID:     IDBadArgs,
			wantDetail: "name: value is required",
		},
		{
			name:       "plain status server code",
			err:        status.Error(codes.Unavailable, "dial tcp 10.0.0.1:8080: refused"),
			wantCode:   codes.Unavailable,
			wantID:     IDUnavailable,
			wantDetail: "service unavailable",
		},
		{
			name:       "downstream from FromStatus",
			err:        errors.FromStatus(status.New(codes.NotFound, notFoundJSON)),
			wantCode:   codes.NotFound,
			wantID:     "storage.file.not_found",
			wantDetail: "no file",
		},
		{
			name:       "context canceled",
			err:        context.Canceled,
			wantCode:   codes.Canceled,
			wantID:     IDCanceled,
			wantDetail: "request canceled",
		},
		{
			name:       "wrapped deadline",
			err:        fmt.Errorf("query: %w", context.DeadlineExceeded),
			wantCode:   codes.DeadlineExceeded,
			wantID:     IDDeadlineExceeded,
			wantDetail: "deadline exceeded",
		},
		{
			name:       "plain error",
			err:        stderrors.New("boom"),
			wantCode:   codes.Internal,
			wantID:     IDInternal,
			wantDetail: "internal error",
		},
		{
			name:       "pkg/errors without code",
			err:        errors.New("x", errors.WithID("a.b")),
			wantCode:   codes.Internal,
			wantID:     IDInternal,
			wantDetail: "internal error",
		},
		{
			name:       "pkg/errors without code takes the code of its cause",
			err:        errors.Wrap(status.Error(codes.NotFound, notFoundJSON)),
			wantCode:   codes.NotFound,
			wantID:     "storage.file.not_found",
			wantDetail: "no file",
		},
		{
			name:       "GRPCStatus returns nil",
			err:        grpcStatusError{},
			wantCode:   codes.Internal,
			wantID:     IDInternal,
			wantDetail: "internal error",
		},
		{
			name:       "GRPCStatus returns ok",
			err:        grpcStatusError{st: status.New(codes.OK, "")},
			wantCode:   codes.Internal,
			wantID:     IDInternal,
			wantDetail: "internal error",
		},
		{
			name:       "pkg/errors with ok code",
			err:        errors.New("x", errors.WithCode(codes.OK)),
			wantCode:   codes.Internal,
			wantID:     IDInternal,
			wantDetail: "internal error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := Status(tt.err)

			assert.Equal(t, tt.wantCode, st.Code())
			assert.Equal(t, errors.Status(tt.wantCode, tt.wantID, tt.wantDetail).Message(), st.Message())
		})
	}
}

func TestStatusHidesServerDetail(t *testing.T) {
	st := Status(errors.Wrap(stderrors.New("pq: relation users does not exist"), errors.WithCode(codes.Internal)))

	require.Equal(t, codes.Internal, st.Code())
	assert.NotContains(t, st.Message(), "relation")
}

func TestIsServerCode(t *testing.T) {
	server := []codes.Code{
		codes.Unknown, codes.Internal, codes.Unavailable,
		codes.DataLoss, codes.Unimplemented, codes.DeadlineExceeded,
	}
	for c := codes.Canceled; c <= codes.Unauthenticated; c++ {
		assert.Equal(t, slices.Contains(server, c), IsServerCode(c), c.String())
	}
}

func TestDefaultID(t *testing.T) {
	tests := map[codes.Code]string{
		codes.Canceled:           IDCanceled,
		codes.Unknown:            IDUnknown,
		codes.InvalidArgument:    IDBadArgs,
		codes.DeadlineExceeded:   IDDeadlineExceeded,
		codes.NotFound:           IDNotFound,
		codes.AlreadyExists:      IDAlreadyExists,
		codes.PermissionDenied:   IDUnauthorized,
		codes.ResourceExhausted:  IDResourceExhausted,
		codes.FailedPrecondition: IDFailedPrecondition,
		codes.Aborted:            IDAborted,
		codes.OutOfRange:         IDOutOfRange,
		codes.Unimplemented:      IDUnimplemented,
		codes.Internal:           IDInternal,
		codes.Unavailable:        IDUnavailable,
		codes.DataLoss:           IDDataLoss,
		codes.Unauthenticated:    IDUnauthenticated,
		codes.Code(99):           IDInternal,
	}

	for c, want := range tests {
		assert.Equal(t, want, DefaultID(c), c.String())
	}

	assert.Equal(t, "api.process.panic", IDPanic)
}
