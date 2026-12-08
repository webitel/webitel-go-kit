package grpcserver

import (
	"context"
	"fmt"
	"io"
	"testing"

	validatepb "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"buf.build/go/protovalidate"
	testvalidatev1 "github.com/grpc-ecosystem/go-grpc-middleware/v2/testing/testvalidate/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"

	"github.com/webitel/webitel-go-kit/infra/transport/internal/errmap"
)

type validateService struct {
	testvalidatev1.UnimplementedTestValidateServiceServer
}

func (validateService) Send(context.Context, *testvalidatev1.SendRequest) (*testvalidatev1.SendResponse, error) {
	return &testvalidatev1.SendResponse{}, nil
}

func (validateService) SendStream(_ *testvalidatev1.SendStreamRequest, _ grpc.ServerStreamingServer[testvalidatev1.SendStreamResponse]) error {
	return nil
}

// startValidateServer starts a server with the validate service and returns a
// client of it.
func startValidateServer(t *testing.T, opts ...Option) testvalidatev1.TestValidateServiceClient {
	t.Helper()

	s, err := New(Config{Addr: "127.0.0.1:0"}, append([]Option{WithoutAuth()}, opts...)...)
	require.NoError(t, err)
	testvalidatev1.RegisterTestValidateServiceServer(s, validateService{})
	require.NoError(t, s.Start(t.Context()))
	t.Cleanup(func() { _ = s.Stop(context.Background()) })

	return testvalidatev1.NewTestValidateServiceClient(dial(t, s, insecure.NewCredentials()))
}

func TestViolationsDetail(t *testing.T) {
	violation := func(path *validatepb.FieldPath, msg, rule string) *protovalidate.Violation {
		return &protovalidate.Violation{Proto: &validatepb.Violation{
			Field: path, Message: proto.String(msg), RuleId: proto.String(rule),
		}}
	}

	tests := []struct {
		name        string
		violations  []*protovalidate.Violation
		wantDetail  string
		wantRuleIDs []string
	}{
		{
			name: "paths",
			violations: []*protovalidate.Violation{
				violation(&validatepb.FieldPath{Elements: []*validatepb.FieldPathElement{
					{FieldName: proto.String("items"), Subscript: &validatepb.FieldPathElement_Index{Index: 2}},
					{FieldName: proto.String("id")},
				}}, "value is required", "required"),
				violation(&validatepb.FieldPath{Elements: []*validatepb.FieldPathElement{
					{FieldName: proto.String("name")},
				}}, "value length must be at least 1 characters", "string.min_len"),
			},
			wantDetail:  "items[2].id: value is required; name: value length must be at least 1 characters",
			wantRuleIDs: []string{"required", "string.min_len"},
		},
		{
			name:        "no field",
			violations:  []*protovalidate.Violation{violation(nil, "must have either a or b", "a_or_b")},
			wantDetail:  "must have either a or b",
			wantRuleIDs: []string{"a_or_b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			detail, ruleIDs := violationsDetail(&protovalidate.ValidationError{Violations: tt.violations})
			assert.Equal(t, tt.wantDetail, detail)
			assert.Equal(t, tt.wantRuleIDs, ruleIDs)
		})
	}
}

func TestValidation(t *testing.T) {
	const detailWant = "message: must be a valid email address"

	unary := func(msg string) func(context.Context, testvalidatev1.TestValidateServiceClient) error {
		return func(ctx context.Context, c testvalidatev1.TestValidateServiceClient) error {
			_, err := c.Send(ctx, &testvalidatev1.SendRequest{Message: msg})

			return err
		}
	}
	stream := func(msg string) func(context.Context, testvalidatev1.TestValidateServiceClient) error {
		return func(ctx context.Context, c testvalidatev1.TestValidateServiceClient) error {
			s, err := c.SendStream(ctx, &testvalidatev1.SendStreamRequest{Message: msg})
			if err != nil {
				return err
			}

			_, err = s.Recv()

			return err
		}
	}

	tests := []struct {
		name      string
		call      func(context.Context, testvalidatev1.TestValidateServiceClient) error
		wantInval bool
		wantErr   error // of a valid call
	}{
		{name: "unary invalid", call: unary("not-an-email"), wantInval: true},
		{name: "stream invalid", call: stream("not-an-email"), wantInval: true},
		{name: "unary valid", call: unary("a@b.co")},
		{name: "stream valid", call: stream("a@b.co"), wantErr: io.EOF},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := logtest.NewRecorder()
			c := startValidateServer(t, debugLogger(rec))
			rec.Reset()

			err := tt.call(t.Context(), c)

			st := status.Convert(err)
			if !tt.wantInval {
				require.Equal(t, tt.wantErr, err)

				return
			}

			require.Equal(t, codes.InvalidArgument, st.Code(), "error: %v", err)
			e := errors.FromStatus(st)
			assert.Equal(t, IDBadArgs, errors.ID(e))
			assert.Equal(t, detailWant, e.Error())
			assert.Empty(t, st.Details())

			records := componentRecords(rec)
			require.Len(t, records, 1)
			ids := recordAttr(records[0], "validation.rule_ids")
			assert.Equal(t, []string{"string.email"}, ids.AsStringSlice())
		})
	}
}

func TestValidation_AfterAuth(t *testing.T) {
	rejectAll := func(context.Context) (context.Context, error) {
		return nil, errors.Unauthenticated("token is missing")
	}
	s, err := New(Config{Addr: "127.0.0.1:0"}, WithAuth(rejectAll))
	require.NoError(t, err)
	testvalidatev1.RegisterTestValidateServiceServer(s, validateService{})
	require.NoError(t, s.Start(t.Context()))
	t.Cleanup(func() { _ = s.Stop(context.Background()) })
	c := testvalidatev1.NewTestValidateServiceClient(dial(t, s, insecure.NewCredentials()))

	_, err = c.Send(t.Context(), &testvalidatev1.SendRequest{Message: "not-an-email"})
	assert.Equal(t, codes.Unauthenticated, status.Code(err), "error: %v", err)

	stream, err := c.SendStream(t.Context(), &testvalidatev1.SendStreamRequest{Message: "not-an-email"})
	require.NoError(t, err)
	_, err = stream.Recv()
	assert.Equal(t, codes.Unauthenticated, status.Code(err), "error: %v", err)
}

func TestValidationError_Compilation(t *testing.T) {
	for _, err := range []error{&protovalidate.CompilationError{}, &protovalidate.RuntimeError{}} {
		got := validationError(err)
		assert.Equal(t, codes.Internal, errors.Code(got))
		assert.Equal(t, "internal error", errors.FromStatus(errmap.Status(got)).Error())
	}
}

func TestValidationError_Wrapped(t *testing.T) {
	verr := &protovalidate.ValidationError{Violations: []*protovalidate.Violation{{Proto: &validatepb.Violation{
		Message: proto.String("value is required"), RuleId: proto.String("required"),
	}}}}

	got := validationError(fmt.Errorf("validate: %w", verr))
	assert.Equal(t, codes.InvalidArgument, errors.Code(got))
	assert.Equal(t, IDBadArgs, errors.ID(got))
	assert.Equal(t, "value is required", got.Error())
}
