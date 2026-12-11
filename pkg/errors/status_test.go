package errors

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestStatus(t *testing.T) {
	st := Status(codes.NotFound, "storage.file.not_found", "file 7 not found")

	assert.Equal(t, codes.NotFound, st.Code())
	assert.Equal(t,
		`{"id":"storage.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}`,
		st.Message(),
	)
}

func TestStatusHTTPCode(t *testing.T) {
	tests := []struct {
		code codes.Code
		want int
	}{
		{codes.OK, 200},
		{codes.Canceled, 499},
		{codes.Unknown, 500},
		{codes.InvalidArgument, 400},
		{codes.DeadlineExceeded, 504},
		{codes.NotFound, 404},
		{codes.AlreadyExists, 409},
		{codes.PermissionDenied, 403},
		{codes.Unauthenticated, 401},
		{codes.ResourceExhausted, 429},
		{codes.FailedPrecondition, 400},
		{codes.Aborted, 409},
		{codes.OutOfRange, 400},
		{codes.Unimplemented, 501},
		{codes.Internal, 500},
		{codes.Unavailable, 503},
		{codes.DataLoss, 500},
		{codes.Code(99), 500},
	}

	for _, tt := range tests {
		t.Run(tt.code.String(), func(t *testing.T) {
			var got struct {
				Code   int    `json:"code"`
				Status string `json:"status"`
			}
			require.NoError(t, json.Unmarshal([]byte(Status(tt.code, "id", "detail").Message()), &got))

			wantStatus := http.StatusText(tt.want)
			if tt.want == 499 {
				wantStatus = "Client Closed Request"
			}

			assert.Equal(t, tt.want, got.Code)
			assert.Equal(t, wantStatus, got.Status)
		})
	}
}

func TestHTTPStatusFromCode(t *testing.T) {
	tests := []struct {
		code codes.Code
		want int
	}{
		{codes.OK, 200},
		{codes.Canceled, 499},
		{codes.Unknown, 500},
		{codes.InvalidArgument, 400},
		{codes.DeadlineExceeded, 504},
		{codes.NotFound, 404},
		{codes.AlreadyExists, 409},
		{codes.PermissionDenied, 403},
		{codes.Unauthenticated, 401},
		{codes.ResourceExhausted, 429},
		{codes.FailedPrecondition, 400},
		{codes.Aborted, 409},
		{codes.OutOfRange, 400},
		{codes.Unimplemented, 501},
		{codes.Internal, 500},
		{codes.Unavailable, 503},
		{codes.DataLoss, 500},
		{codes.Code(99), 500},
	}

	for _, tt := range tests {
		t.Run(tt.code.String(), func(t *testing.T) {
			assert.Equal(t, tt.want, HTTPStatusFromCode(tt.code))
		})
	}
}

func TestFromStatus(t *testing.T) {
	tests := []struct {
		name     string
		st       *status.Status
		wantNil  bool
		wantCode codes.Code
		wantID   string
		wantText string
	}{
		{name: "nil", st: nil, wantNil: true},
		{name: "ok", st: status.New(codes.OK, ""), wantNil: true},
		{
			name:     "gateway json",
			st:       status.New(codes.NotFound, `{"id":"storage.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}`),
			wantCode: codes.NotFound,
			wantID:   "storage.file.not_found",
			wantText: "file 7 not found",
		},
		{
			name:     "plain message",
			st:       status.New(codes.Unavailable, "upstream reset"),
			wantCode: codes.Unavailable,
			wantText: "upstream reset",
		},
		{
			name:     "foreign json",
			st:       status.New(codes.InvalidArgument, `{"foo":"bar"}`),
			wantCode: codes.InvalidArgument,
			wantText: `{"foo":"bar"}`,
		},
		{
			name:     "foreign json with id and message",
			st:       status.New(codes.Internal, `{"id":"x","message":"y"}`),
			wantCode: codes.Internal,
			wantText: `{"id":"x","message":"y"}`,
		},
		{
			name:     "json with id and empty detail",
			st:       status.New(codes.NotFound, `{"id":"storage.file.not_found","detail":"","code":404}`),
			wantCode: codes.NotFound,
			wantID:   "storage.file.not_found",
			wantText: "storage.file.not_found",
		},
		{
			name:     "json without id",
			st:       status.New(codes.Aborted, `{"detail":"x","code":409}`),
			wantCode: codes.Aborted,
			wantText: "x",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := FromStatus(tt.st)
			if tt.wantNil {
				require.NoError(t, err)

				return
			}

			require.Error(t, err)
			assert.Equal(t, tt.wantCode, Code(err))
			assert.Equal(t, tt.wantID, ID(err))
			assert.Equal(t, tt.wantText, err.Error())
			assert.Equal(t, tt.st.Code(), status.Code(err))

			var gs interface{ GRPCStatus() *status.Status }
			require.True(t, As(err, &gs))
			assert.Equal(t, tt.st.Message(), gs.GRPCStatus().Message())
		})
	}
}

func TestFromStatusRoundTrip(t *testing.T) {
	err := FromStatus(Status(codes.PermissionDenied, "cases.access.denied", "no access"))

	assert.Equal(t, codes.PermissionDenied, Code(err))
	assert.Equal(t, "cases.access.denied", ID(err))
	assert.Equal(t, "no access", err.Error())
}
