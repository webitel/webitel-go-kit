package grpcserver

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	grpchealth "google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	testgrpc "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	rpb "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"

	"github.com/webitel/webitel-go-kit/pkg/errors"
	"github.com/webitel/webitel-go-kit/pkg/logging"
	"github.com/webitel/webitel-go-kit/pkg/logging/logtest"
)

type userKey struct{}

// overrideService is a TestService with the AuthFuncOverride method of
// go-grpc-middleware's auth package.
type overrideService struct {
	*testService

	calls atomic.Int32
}

func (s *overrideService) AuthFuncOverride(ctx context.Context, _ string) (context.Context, error) {
	s.calls.Add(1)

	return ctx, nil
}

func TestAuth(t *testing.T) {
	const (
		unauthenticatedMsg = `{"id":"api.process.unauthenticated","detail":"token is missing","code":401,"status":"Unauthorized"}`
		internalMsg        = `{"id":"api.process.internal","detail":"internal error","code":500,"status":"Internal Server Error"}`
	)

	reflectionCall := func(ctx context.Context, conn *grpc.ClientConn) error {
		stream, err := rpb.NewServerReflectionClient(conn).ServerReflectionInfo(ctx)
		if err != nil {
			return err
		}

		if err := stream.Send(&rpb.ServerReflectionRequest{
			MessageRequest: &rpb.ServerReflectionRequest_ListServices{},
		}); err != nil {
			return err
		}

		_, err = stream.Recv()

		return err
	}
	healthCall := func(ctx context.Context, conn *grpc.ClientConn) error {
		_, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})

		return err
	}
	unary := func(ctx context.Context, conn *grpc.ClientConn) error {
		return unaryCall(ctx, testgrpc.NewTestServiceClient(conn))
	}
	empty := func(ctx context.Context, conn *grpc.ClientConn) error {
		_, err := testgrpc.NewTestServiceClient(conn).EmptyCall(ctx, &testgrpc.Empty{})

		return err
	}
	stream := func(ctx context.Context, conn *grpc.ClientConn) error {
		return streamCall(ctx, testgrpc.NewTestServiceClient(conn))
	}

	tests := []struct {
		name      string
		cfg       Config
		override  bool // the service has AuthFuncOverride
		opts      func(AuthFunc) []Option
		token     string
		call      func(context.Context, *grpc.ClientConn) error
		wantCode  codes.Code
		wantMsg   string
		wantCalls int32
		wantUser  bool
	}{
		{
			name:      "no token",
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			call:      unary,
			wantCode:  codes.Unauthenticated,
			wantMsg:   unauthenticatedMsg,
			wantCalls: 1,
		},
		{
			name:      "no token in stream",
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			call:      stream,
			wantCode:  codes.Unauthenticated,
			wantMsg:   unauthenticatedMsg,
			wantCalls: 1,
		},
		{
			name:      "service with AuthFuncOverride",
			override:  true,
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			call:      unary,
			wantCode:  codes.Unauthenticated,
			wantMsg:   unauthenticatedMsg,
			wantCalls: 1,
		},
		{
			name:      "service with AuthFuncOverride in stream",
			override:  true,
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			call:      stream,
			wantCode:  codes.Unauthenticated,
			wantMsg:   unauthenticatedMsg,
			wantCalls: 1,
		},
		{
			name:      "token",
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			token:     "ok",
			call:      unary,
			wantCode:  codes.OK,
			wantCalls: 1,
			wantUser:  true,
		},
		{
			name:      "token in stream",
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			token:     "ok",
			call:      stream,
			wantCode:  codes.OK,
			wantCalls: 1,
			wantUser:  true,
		},
		{
			name:      "nil context",
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			token:     "nil-context",
			call:      unary,
			wantCode:  codes.Internal,
			wantMsg:   internalMsg,
			wantCalls: 1,
		},
		{
			name:      "nil context in stream",
			opts:      func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			token:     "nil-context",
			call:      stream,
			wantCode:  codes.Internal,
			wantMsg:   internalMsg,
			wantCalls: 1,
		},
		{
			name: "public method",
			opts: func(fn AuthFunc) []Option {
				return []Option{WithAuth(fn), WithPublicMethods("/grpc.testing.TestService/UnaryCall")}
			},
			call:     unary,
			wantCode: codes.OK,
		},
		{
			name: "method not in public methods",
			opts: func(fn AuthFunc) []Option {
				return []Option{WithAuth(fn), WithPublicMethods("/grpc.testing.TestService/UnaryCall")}
			},
			call:      empty,
			wantCode:  codes.Unauthenticated,
			wantMsg:   unauthenticatedMsg,
			wantCalls: 1,
		},
		{
			name:     "health",
			opts:     func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			call:     healthCall,
			wantCode: codes.OK,
		},
		{
			name:     "reflection",
			cfg:      Config{Reflection: true},
			opts:     func(fn AuthFunc) []Option { return []Option{WithAuth(fn)} },
			call:     reflectionCall,
			wantCode: codes.OK,
		},
		{
			name:     "without auth",
			opts:     func(AuthFunc) []Option { return []Option{WithoutAuth()} },
			call:     unary,
			wantCode: codes.OK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32

			authFn := func(ctx context.Context) (context.Context, error) {
				calls.Add(1)

				switch v := metadata.ValueFromIncomingContext(ctx, "x-webitel-access"); {
				case len(v) == 0 || (v[0] != "ok" && v[0] != "nil-context"):
					return nil, errors.Unauthenticated("token is missing")
				case v[0] == "nil-context":
					return nil, nil //nolint:nilnil // a nil context without an error is the contract violation under test
				}

				return context.WithValue(ctx, userKey{}, "user-1"), nil
			}

			var user atomic.Value

			svc := &testService{
				unaryCall: func(ctx context.Context, _ *testgrpc.SimpleRequest) (*testgrpc.SimpleResponse, error) {
					if v, ok := ctx.Value(userKey{}).(string); ok {
						user.Store(v)
					}

					return &testgrpc.SimpleResponse{}, nil
				},
				streamingOutputCall: func(_ *testgrpc.StreamingOutputCallRequest, ss grpc.ServerStreamingServer[testgrpc.StreamingOutputCallResponse]) error {
					if v, ok := ss.Context().Value(userKey{}).(string); ok {
						user.Store(v)
					}

					return ss.Send(&testgrpc.StreamingOutputCallResponse{})
				},
			}

			var impl testgrpc.TestServiceServer = svc

			override := &overrideService{testService: svc}
			if tt.override {
				impl = override
			}

			cfg := tt.cfg
			cfg.Addr = "127.0.0.1:0"
			s, err := New(cfg, tt.opts(authFn)...)
			require.NoError(t, err)
			testgrpc.RegisterTestServiceServer(s, impl)
			healthpb.RegisterHealthServer(s, grpchealth.NewServer())
			require.NoError(t, s.Start(t.Context()))
			t.Cleanup(func() { _ = s.Stop(context.Background()) })
			conn := dial(t, s, insecure.NewCredentials())

			ctx := t.Context()
			if tt.token != "" {
				ctx = metadata.AppendToOutgoingContext(ctx, "x-webitel-access", tt.token)
			}

			err = tt.call(ctx, conn)
			st := status.Convert(err)
			require.Equal(t, tt.wantCode, st.Code(), "error: %v", err)

			if tt.wantMsg != "" {
				require.JSONEq(t, tt.wantMsg, st.Message())
			}

			assert.Equal(t, tt.wantCalls, calls.Load())
			assert.Zero(t, override.calls.Load(), "AuthFuncOverride calls")

			if tt.wantUser {
				assert.Equal(t, "user-1", user.Load())
			}
		})
	}
}

func TestAuth_Panic(t *testing.T) {
	const panicMsg = `{"id":"api.process.panic","detail":"internal error","code":500,"status":"Internal Server Error"}`

	rec := logtest.NewRecorder()
	authFn := func(context.Context) (context.Context, error) {
		panic("secret panic value")
	}
	_, conn := startServer(t, &testService{}, Config{}, debugLogger(rec), WithAuth(authFn))
	rec.Reset()

	err := unaryCall(t.Context(), testgrpc.NewTestServiceClient(conn))
	st := status.Convert(err)
	require.Equal(t, codes.Internal, st.Code(), "error: %v", err)
	require.JSONEq(t, panicMsg, st.Message())

	records := componentRecords(rec)
	require.Len(t, records, 1)
	assert.Equal(t, logging.LevelError.Severity(), records[0].Severity())
}

func TestNew_PublicMethodFormat(t *testing.T) {
	tests := []struct {
		name    string
		method  string
		wantErr bool
	}{
		{name: "full method", method: "/grpc.testing.TestService/UnaryCall"},
		{name: "no leading slash", method: "grpc.testing.TestService/UnaryCall", wantErr: true},
		{name: "three segments", method: "/a/b/c", wantErr: true},
		{name: "wildcard", method: "/pkg.S/*", wantErr: true},
		{name: "empty method", method: "/pkg.S/", wantErr: true},
		{name: "empty service", method: "//M", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := New(Config{Addr: ":0"}, WithoutAuth(), WithPublicMethods(tt.method))
			if tt.wantErr {
				require.ErrorContains(t, err, tt.method)

				return
			}

			require.NoError(t, err)
			require.NoError(t, s.Stop(t.Context()))
		})
	}
}
