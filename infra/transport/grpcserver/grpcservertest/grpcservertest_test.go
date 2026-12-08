package grpcservertest

import (
	"context"
	"testing"

	testvalidatev1 "github.com/grpc-ecosystem/go-grpc-middleware/v2/testing/testvalidate/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"

	"github.com/webitel/webitel-go-kit/infra/transport/grpcserver"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type testService struct {
	testgrpc.UnimplementedTestServiceServer
}

func (testService) UnaryCall(context.Context, *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
	return nil, errors.NotFound("file 7 not found", errors.WithID("storage.file.not_found"))
}

type validateService struct {
	testvalidatev1.UnimplementedTestValidateServiceServer
}

func (validateService) Send(context.Context, *testvalidatev1.SendRequest) (*testvalidatev1.SendResponse, error) {
	return &testvalidatev1.SendResponse{}, nil
}

func TestNew(t *testing.T) {
	t.Run("error format", func(t *testing.T) {
		conn := New(t, func(s grpc.ServiceRegistrar) {
			testgrpc.RegisterTestServiceServer(s, testService{})
		})

		_, err := testgrpc.NewTestServiceClient(conn).UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
		st := status.Convert(err)
		require.Equal(t, codes.NotFound, st.Code(), "error: %v", err)
		assert.JSONEq(t, `{"id":"storage.file.not_found","detail":"file 7 not found","code":404,"status":"Not Found"}`, st.Message())
	})

	t.Run("auth", func(t *testing.T) {
		rejectAll := func(context.Context) (context.Context, error) {
			return nil, errors.Unauthenticated("token is missing")
		}
		conn := New(t, func(s grpc.ServiceRegistrar) {
			testgrpc.RegisterTestServiceServer(s, testService{})
		}, grpcserver.WithAuth(rejectAll))

		_, err := testgrpc.NewTestServiceClient(conn).UnaryCall(t.Context(), &testgrpc.SimpleRequest{})
		assert.Equal(t, codes.Unauthenticated, status.Code(err), "error: %v", err)
	})

	t.Run("validation", func(t *testing.T) {
		conn := New(t, func(s grpc.ServiceRegistrar) {
			testvalidatev1.RegisterTestValidateServiceServer(s, validateService{})
		})

		_, err := testvalidatev1.NewTestValidateServiceClient(conn).Send(t.Context(), &testvalidatev1.SendRequest{Message: "not-an-email"})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "error: %v", err)
	})
}
