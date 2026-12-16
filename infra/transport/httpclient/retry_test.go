package httpclient

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
	"github.com/webitel/webitel-go-kit/infra/transport/internal/tlstest"
)

// statusServer answers request n with statuses[n], repeating the last; 0 closes the connection.
type statusServer struct {
	*httptest.Server

	attempts atomic.Int32
	mu       sync.Mutex
	bodies   []string
	times    []time.Time
}

func newStatusServer(t *testing.T, header http.Header, statuses ...int) *statusServer {
	t.Helper()

	s := &statusServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(s.attempts.Add(1)) - 1
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		s.times = append(s.times, time.Now())
		s.mu.Unlock()

		status := statuses[min(n, len(statuses)-1)]
		if status == 0 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}

			return
		}
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(s.Close)

	return s
}

func fastRetry() RetryPolicy {
	return RetryPolicy{InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond}
}

func TestRetry(t *testing.T) {
	post := fastRetry()
	post.Methods = []string{http.MethodPost}

	three := fastRetry()
	three.MaxAttempts = 3

	tests := []struct {
		name         string
		retry        *RetryPolicy
		method       string
		body         func() io.Reader
		statuses     []int
		wantAttempts int32
		wantStatus   int
	}{
		{"default GET", new(fastRetry()), http.MethodGet, nil, []int{503, 200}, 2, 200},
		{"connection closed", new(fastRetry()), http.MethodGet, nil, []int{0, 200}, 2, 200},
		{"status not retried", new(fastRetry()), http.MethodGet, nil, []int{500, 200}, 1, 500},
		{"without WithRetry", nil, http.MethodGet, nil, []int{503}, 1, 503},
		{"POST not in methods", new(fastRetry()), http.MethodPost, func() io.Reader { return bytes.NewReader([]byte("payload")) }, []int{503, 200}, 1, 503},
		{"POST in methods", &post, http.MethodPost, func() io.Reader { return strings.NewReader("payload") }, []int{503, 200}, 2, 200},
		{"body without GetBody", &post, http.MethodPost, func() io.Reader { return io.NopCloser(strings.NewReader("payload")) }, []int{503, 200}, 1, 503},
		{"attempts exhausted", &three, http.MethodGet, nil, []int{503, 503, 503, 503}, 3, 503},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newStatusServer(t, nil, tt.statuses...)

			opts := []Option{WithInternalTargets()}
			if tt.retry != nil {
				opts = append(opts, WithRetry(*tt.retry))
			}
			c, err := New(Config{}, opts...)
			require.NoError(t, err)

			var body io.Reader
			if tt.body != nil {
				body = tt.body()
			}
			req, err := http.NewRequestWithContext(t.Context(), tt.method, srv.URL, body)
			require.NoError(t, err)

			resp, err := c.Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			assert.Equal(t, tt.wantAttempts, srv.attempts.Load())
			if tt.body != nil {
				srv.mu.Lock()
				defer srv.mu.Unlock()
				for _, b := range srv.bodies {
					assert.Equal(t, "payload", b)
				}
			}
		})
	}
}

func TestRetryAfter(t *testing.T) {
	t.Run("waits", func(t *testing.T) {
		srv := newStatusServer(t, http.Header{"Retry-After": {"1"}}, 429, 200)

		c, err := New(Config{}, WithInternalTargets(), WithRetry(RetryPolicy{MaxBackoff: 2 * time.Second}))
		require.NoError(t, err)

		resp, err := c.Get(srv.URL)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		assert.Equal(t, 200, resp.StatusCode)
		require.Equal(t, int32(2), srv.attempts.Load())
		srv.mu.Lock()
		defer srv.mu.Unlock()
		assert.GreaterOrEqual(t, srv.times[1].Sub(srv.times[0]), time.Second)
	})

	t.Run("date", func(t *testing.T) {
		at := time.Now().Add(time.Second).UTC().Format(http.TimeFormat)
		srv := newStatusServer(t, http.Header{"Retry-After": {at}}, 503, 200)

		c, err := New(Config{}, WithInternalTargets(), WithRetry(RetryPolicy{MaxBackoff: 2 * time.Second}))
		require.NoError(t, err)

		resp, err := c.Get(srv.URL)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		assert.Equal(t, 200, resp.StatusCode)
		assert.Equal(t, int32(2), srv.attempts.Load())
	})

	tests := []struct {
		name     string
		after    string
		deadline time.Duration
	}{
		{"longer than max backoff", "120", 0},
		{"past deadline", "1", 500 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := newStatusServer(t, http.Header{"Retry-After": {tt.after}}, 429, 200)

			c, err := New(Config{}, WithInternalTargets(), WithRetry(RetryPolicy{}))
			require.NoError(t, err)

			ctx := t.Context()
			if tt.deadline > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tt.deadline)
				defer cancel()
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			require.NoError(t, err)

			start := time.Now()
			resp, err := c.Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			assert.Equal(t, 429, resp.StatusCode)
			assert.Equal(t, int32(1), srv.attempts.Load())
			assert.Less(t, time.Since(start), 400*time.Millisecond)
		})
	}

	t.Run("canceled while waiting", func(t *testing.T) {
		srv := newStatusServer(t, http.Header{"Retry-After": {"1"}}, 429, 200)

		c, err := New(Config{}, WithInternalTargets(), WithRetry(RetryPolicy{}))
		require.NoError(t, err)

		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(50*time.Millisecond, cancel)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		require.NoError(t, err)

		start := time.Now()
		resp, err := c.Do(req)
		if resp != nil {
			_ = resp.Body.Close()
		}
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, int32(1), srv.attempts.Load())
		assert.Less(t, time.Since(start), 500*time.Millisecond)
	})
}

func TestRetryTLSVerification(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	caFile, _, _ := tlstest.NewCA(t).Write(t, t.TempDir(), "localhost")
	c, err := New(Config{TLS: TLS{CA: caFile}}, WithInternalTargets(), WithRetry(fastRetry()))
	require.NoError(t, err)
	t.Cleanup(c.CloseIdleConnections)

	// srv.URL is https://127.0.0.1:<port>: no server name to verify against the CA.
	resp, err := c.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.ErrorAs(t, err, new(*tls.CertificateVerificationError))
	assert.Eventually(t, func() bool { return conns.Load() == 1 }, time.Second, 10*time.Millisecond)
	assert.Never(t, func() bool { return conns.Load() > 1 }, 50*time.Millisecond, 10*time.Millisecond)
}

// countingClient builds the client of [New] with a counter of dials.
func countingClient(t *testing.T, opts ...Option) (*http.Client, *atomic.Int32) {
	t.Helper()

	var o options
	for _, opt := range opts {
		opt(&o)
	}
	cfg, err := Config{}.withDefaults()
	require.NoError(t, err)
	if o.retry != nil {
		p, err := o.retry.withDefaults()
		require.NoError(t, err)
		o.retry = &p
	}

	tr, _, err := newTransport(cfg, &o)
	require.NoError(t, err)

	var dials atomic.Int32
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)

		return dial(ctx, network, addr)
	}

	return &http.Client{Transport: chain(tr, &o)}, &dials
}

func TestRetryDenied(t *testing.T) {
	srv := newStatusServer(t, nil, 200)

	c, dials := countingClient(t, WithEgressPolicy(egress.Policy{}), WithRetry(fastRetry()))

	resp, err := c.Get(srv.URL)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.ErrorIs(t, err, egress.ErrDenied)
	assert.Equal(t, int32(1), dials.Load())
	assert.Zero(t, srv.attempts.Load())
}

func TestRetryPolicyValidate(t *testing.T) {
	tests := []struct {
		name string
		p    RetryPolicy
		want string
	}{
		{"negative attempts", RetryPolicy{MaxAttempts: -1}, "from 0 to 10"},
		{"too many attempts", RetryPolicy{MaxAttempts: 11}, "from 0 to 10"},
		{"negative initial backoff", RetryPolicy{InitialBackoff: -1}, "must not be negative"},
		{"negative max backoff", RetryPolicy{MaxBackoff: -1}, "must not be negative"},
		{"max below initial", RetryPolicy{InitialBackoff: 2 * time.Second, MaxBackoff: time.Second}, "less than InitialBackoff"},
		{"infinite multiplier", RetryPolicy{BackoffMultiplier: math.Inf(1)}, "finite and not negative"},
		{"NaN multiplier", RetryPolicy{BackoffMultiplier: math.NaN()}, "finite and not negative"},
		{"negative multiplier", RetryPolicy{BackoffMultiplier: -2}, "finite and not negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := New(Config{}, WithInternalTargets(), WithRetry(tt.p))
			require.Error(t, err)
			assert.Nil(t, c)
			assert.Contains(t, err.Error(), "httpclient: ")
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestRetryPolicyDefaults(t *testing.T) {
	statuses := []int{503}
	var o options
	WithRetry(RetryPolicy{Statuses: statuses})(&o)
	statuses[0] = 500

	got, err := o.retry.withDefaults()
	require.NoError(t, err)
	assert.Equal(t, RetryPolicy{
		MaxAttempts:       3,
		InitialBackoff:    100 * time.Millisecond,
		MaxBackoff:        time.Second,
		BackoffMultiplier: 2,
		Statuses:          []int{503},
		Methods:           []string{"GET", "HEAD", "OPTIONS", "PUT", "DELETE"},
	}, got)
}

func TestRetryBackoff(t *testing.T) {
	p := RetryPolicy{InitialBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond, BackoffMultiplier: 2}

	tests := []struct {
		attempt int
		ceiling time.Duration
	}{
		{2, 10 * time.Millisecond},
		{3, 20 * time.Millisecond},
		{4, 40 * time.Millisecond},
		{5, 50 * time.Millisecond},
		{10, 50 * time.Millisecond},
	}
	for _, tt := range tests {
		for range 100 {
			d := p.backoff(tt.attempt)
			assert.GreaterOrEqual(t, d, time.Duration(0))
			assert.Less(t, d, tt.ceiling)
		}
	}
}

func TestRetryResendCount(t *testing.T) {
	tests := []struct {
		name string
		path string
		want []int // 0 is no attribute
	}{
		{"retry", "/b", []int{0, 1}},
		{"redirect then retry", "/a", []int{0, 1, 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			setGlobals(t, sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)), sdkmetric.NewMeterProvider())

			var b atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/a" {
					http.Redirect(w, r, "/b", http.StatusFound)

					return
				}
				if b.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
			}))
			t.Cleanup(srv.Close)

			c, err := New(Config{}, WithInternalTargets(), WithRetry(fastRetry()))
			require.NoError(t, err)

			resp, err := c.Get(srv.URL + tt.path)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, http.StatusOK, resp.StatusCode)

			var got []int
			for _, s := range rec.Ended() {
				if s.SpanKind() != trace.SpanKindClient {
					continue
				}
				n := 0
				for _, kv := range s.Attributes() {
					if kv.Key == semconv.HTTPRequestResendCountKey {
						n = int(kv.Value.AsInt64())
					}
				}
				got = append(got, n)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}
