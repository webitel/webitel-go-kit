package ratelimit

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	testpb "google.golang.org/grpc/interop/grpc_testing"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type fakeStream struct {
	headers  int
	sends    int
	trailers metadata.MD
}

func (s *fakeStream) Method() string { return "/test/Method" }

func (s *fakeStream) SetHeader(metadata.MD) error {
	s.headers++

	return nil
}

func (s *fakeStream) SendHeader(metadata.MD) error {
	s.sends++

	return nil
}

func (s *fakeStream) SetTrailer(md metadata.MD) error {
	s.trailers = metadata.Join(s.trailers, md)

	return nil
}

func TestGrpcResponse(t *testing.T) {
	tests := []struct {
		name     string
		res      *Status
		wantErr  error
		wantAs   bool
		trailers map[string]string
	}{
		{name: "nil", res: nil},
		{name: "allowed without limit", res: &Status{Allowed: 1}},
		{name: "forbidden", res: &Status{}, wantErr: ErrForbidden},
		{
			name: "within limit",
			res:  &Status{Limit: 10, Allowed: 1, Remaining: 9, ResetAfter: 30 * time.Second},
			trailers: map[string]string{
				H2LimitQuota:      "10",
				H2LimitRemaining:  "9",
				H2LimitResetAfter: "30",
			},
		},
		{
			name:   "exceeded with short pushback",
			res:    &Status{Limit: 10, ResetAfter: time.Second, RetryAfter: 250 * time.Millisecond},
			wantAs: true,
			trailers: map[string]string{
				H2LimitQuota:        "10",
				H2LimitResetAfter:   "1",
				H2RetryAfter:        "1",
				grpcRetryPushbackMS: "250",
			},
		},
		{
			name:   "sub-millisecond pushback rounds up",
			res:    &Status{Limit: 10, ResetAfter: time.Second, RetryAfter: 300 * time.Microsecond},
			wantAs: true,
			trailers: map[string]string{
				H2LimitQuota:        "10",
				H2LimitResetAfter:   "1",
				H2RetryAfter:        "1",
				grpcRetryPushbackMS: "1",
			},
		},
		{
			name:   "fractional pushback rounds up",
			res:    &Status{Limit: 10, ResetAfter: time.Second, RetryAfter: 1500 * time.Microsecond},
			wantAs: true,
			trailers: map[string]string{
				H2LimitQuota:        "10",
				H2LimitResetAfter:   "1",
				H2RetryAfter:        "1",
				grpcRetryPushbackMS: "2",
			},
		},
		{
			name:   "pushback at one second",
			res:    &Status{Limit: 10, ResetAfter: time.Second, RetryAfter: time.Second},
			wantAs: true,
			trailers: map[string]string{
				H2LimitQuota:        "10",
				H2LimitResetAfter:   "1",
				H2RetryAfter:        "1",
				grpcRetryPushbackMS: "1000",
			},
		},
		{
			name:   "no pushback above one second",
			res:    &Status{Limit: 10, ResetAfter: 2 * time.Second, RetryAfter: 1500 * time.Millisecond},
			wantAs: true,
			trailers: map[string]string{
				H2LimitQuota:      "10",
				H2LimitResetAfter: "2",
				H2RetryAfter:      "2",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := &fakeStream{}
			ctx := grpc.NewContextWithServerTransportStream(context.Background(), stream)

			err := GrpcResponse(ctx, tt.res)

			switch {
			case tt.wantErr != nil:
				require.ErrorIs(t, err, tt.wantErr)
			case tt.wantAs:
				var rl *Error
				require.ErrorAs(t, err, &rl)
			default:
				require.NoError(t, err)
			}

			got := map[string]string{}

			for k, v := range stream.trailers {
				require.Len(t, v, 1, k)
				got[k] = v[0]
			}

			want := tt.trailers
			if want == nil {
				want = map[string]string{}
			}

			assert.Equal(t, want, got)
			assert.Zero(t, stream.headers)
			assert.Zero(t, stream.sends)
		})
	}

	t.Run("no stream", func(t *testing.T) {
		require.NoError(t, GrpcResponse(context.Background(), &Status{Limit: 1, Allowed: 1}))

		res := &Status{Limit: 1, RetryAfter: time.Second}
		err := GrpcResponse(context.Background(), res)
		require.Error(t, err)
		assert.Equal(t, res.Err(), err)
	})
}

type staticHandler struct {
	calls    atomic.Int32
	statuses []*Status
}

func (h *staticHandler) LimitRequest(*Request) (*Status, error) {
	i := int(h.calls.Add(1)) - 1
	if i >= len(h.statuses) {
		i = len(h.statuses) - 1
	}

	return h.statuses[i], nil
}

type emptyService struct {
	testpb.UnimplementedTestServiceServer

	calls atomic.Int32
}

func (s *emptyService) EmptyCall(context.Context, *testpb.Empty) (*testpb.Empty, error) {
	s.calls.Add(1)

	return &testpb.Empty{}, nil
}

func dialLimited(t *testing.T, h Handler, svc testpb.TestServiceServer, opts ...grpc.DialOption) testpb.TestServiceClient {
	t.Helper()

	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(GrpcUnaryServerInterceptor(h)))
	testpb.RegisterTestServiceServer(srv, svc)

	go func() { _ = srv.Serve(lis) }()

	t.Cleanup(srv.Stop)

	opts = append(opts,
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	conn, err := grpc.NewClient("passthrough:///bufnet", opts...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return testpb.NewTestServiceClient(conn)
}

func TestGrpcUnaryServerInterceptor_TrailersOnly(t *testing.T) {
	t.Run("retry on pushback", func(t *testing.T) {
		h := &staticHandler{statuses: []*Status{
			{Limit: 1, ResetAfter: 10 * time.Millisecond, RetryAfter: 10 * time.Millisecond},
			{Limit: 1, Allowed: 1},
		}}
		svc := &emptyService{}
		client := dialLimited(t, h, svc, grpc.WithDefaultServiceConfig(`{"methodConfig":[{"name":[{}],"retryPolicy":{"maxAttempts":2,"initialBackoff":"5s","maxBackoff":"5s","backoffMultiplier":1,"retryableStatusCodes":["RESOURCE_EXHAUSTED"]}}]}`))

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		_, err := client.EmptyCall(ctx, &testpb.Empty{})

		require.NoError(t, err)
		assert.EqualValues(t, 2, h.calls.Load())
		assert.EqualValues(t, 1, svc.calls.Load())
	})

	t.Run("flood wait with trailers", func(t *testing.T) {
		h := &staticHandler{statuses: []*Status{
			{Limit: 1, ResetAfter: time.Second, RetryAfter: time.Second},
		}}
		svc := &emptyService{}
		client := dialLimited(t, h, svc)

		var md metadata.MD

		_, err := client.EmptyCall(context.Background(), &testpb.Empty{}, grpc.Trailer(&md))

		require.Equal(t, codes.ResourceExhausted, status.Code(err))
		assert.JSONEq(t,
			`{"id":"ratelimit.flood_wait","detail":"service: too many requests","code":429,"status":"Too Many Requests"}`,
			status.Convert(err).Message(),
		)
		assert.Equal(t, []string{"1"}, md.Get(H2LimitQuota))
		assert.Equal(t, []string{"1"}, md.Get(H2RetryAfter))
		assert.Zero(t, svc.calls.Load())
	})
	t.Run("forbidden", func(t *testing.T) {
		h := &staticHandler{statuses: []*Status{{}}}
		svc := &emptyService{}
		client := dialLimited(t, h, svc)

		_, err := client.EmptyCall(context.Background(), &testpb.Empty{})

		require.Equal(t, codes.PermissionDenied, status.Code(err))
		assert.JSONEq(t,
			`{"id":"ratelimit.forbidden","detail":"service: forbidden request","code":403,"status":"Forbidden"}`,
			status.Convert(err).Message(),
		)
		assert.Zero(t, svc.calls.Load())
	})
}
