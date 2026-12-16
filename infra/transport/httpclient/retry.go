package httpclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

type RetryPolicy struct {
	MaxAttempts       int // the first attempt included; 1 turns retries off
	InitialBackoff    time.Duration
	MaxBackoff        time.Duration
	BackoffMultiplier float64
	Statuses          []int    // response statuses that are retried
	Methods           []string // methods that are retried
}

func WithRetry(p RetryPolicy) Option {
	p.Statuses = slices.Clone(p.Statuses)
	p.Methods = slices.Clone(p.Methods)

	return func(o *options) { o.retry = &p }
}

const maxRetryAttempts = 10

const drainLimit = 4 << 10

func (p RetryPolicy) withDefaults() (RetryPolicy, error) {
	switch {
	case p.MaxAttempts < 0 || p.MaxAttempts > maxRetryAttempts:
		return p, errors.New("httpclient: RetryPolicy.MaxAttempts must be from 0 to 10")
	case p.InitialBackoff < 0 || p.MaxBackoff < 0:
		return p, errors.New("httpclient: RetryPolicy backoff must not be negative")
	case p.BackoffMultiplier < 0 || math.IsNaN(p.BackoffMultiplier) || math.IsInf(p.BackoffMultiplier, 0):
		return p, errors.New("httpclient: RetryPolicy.BackoffMultiplier must be finite and not negative")
	}

	if p.MaxAttempts == 0 {
		p.MaxAttempts = 3
	}
	if p.InitialBackoff == 0 {
		p.InitialBackoff = 100 * time.Millisecond
	}
	if p.MaxBackoff == 0 {
		p.MaxBackoff = time.Second
	}
	if p.BackoffMultiplier == 0 {
		p.BackoffMultiplier = 2
	}
	if p.Statuses == nil {
		p.Statuses = []int{
			http.StatusTooManyRequests,
			http.StatusBadGateway,
			http.StatusServiceUnavailable,
			http.StatusGatewayTimeout,
		}
	}
	if p.Methods == nil {
		p.Methods = []string{
			http.MethodGet,
			http.MethodHead,
			http.MethodOptions,
			http.MethodPut,
			http.MethodDelete,
		}
	}

	if p.MaxBackoff < p.InitialBackoff {
		return p, errors.New("httpclient: RetryPolicy.MaxBackoff must not be less than InitialBackoff")
	}

	return p, nil
}

func (p RetryPolicy) backoff(attempt int) time.Duration {
	ceiling := float64(p.InitialBackoff) * math.Pow(p.BackoffMultiplier, float64(attempt-2))

	d := p.MaxBackoff
	if ceiling < float64(p.MaxBackoff) {
		d = time.Duration(ceiling)
	}
	if d <= 0 {
		return 0
	}

	return rand.N(d)
}

type retryTripper struct {
	next http.RoundTripper
	p    RetryPolicy
}

type attemptKey struct{}

func (r *retryTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()

	method := req.Method
	if method == "" {
		method = http.MethodGet
	}

	attempts := r.p.MaxAttempts
	hasBody := req.Body != nil && req.Body != http.NoBody
	if !slices.Contains(r.p.Methods, method) || (hasBody && req.GetBody == nil) {
		attempts = 1
	}

	next := req
	for attempt := 1; ; attempt++ {
		resp, err := r.next.RoundTrip(next)
		if attempt == attempts || !r.retryable(ctx, resp, err) {
			return resp, err
		}

		wait, ok := r.wait(ctx, attempt+1, resp)
		if !ok {
			return resp, err
		}

		if resp != nil {
			_, _ = io.CopyN(io.Discard, resp.Body, drainLimit)
			_ = resp.Body.Close()
		}

		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}

		next = req.Clone(context.WithValue(ctx, attemptKey{}, attempt))
		if hasBody {
			if next.Body, err = req.GetBody(); err != nil {
				return nil, err
			}
		}
	}
}

func (r *retryTripper) CloseIdleConnections() { closeIdle(r.next) }

func (r *retryTripper) retryable(ctx context.Context, resp *http.Response, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if err == nil {
		return slices.Contains(r.p.Statuses, resp.StatusCode)
	}

	var (
		certErr      *tls.CertificateVerificationError
		authorityErr x509.UnknownAuthorityError
		hostnameErr  x509.HostnameError
		invalidErr   x509.CertificateInvalidError
	)

	return !errors.Is(err, egress.ErrDenied) &&
		!errors.Is(err, ErrResponseTooLarge) &&
		!errors.As(err, &certErr) &&
		!errors.As(err, &authorityErr) &&
		!errors.As(err, &hostnameErr) &&
		!errors.As(err, &invalidErr)
}

func (r *retryTripper) wait(ctx context.Context, attempt int, resp *http.Response) (time.Duration, bool) {
	d := r.p.backoff(attempt)
	if resp != nil {
		if after, ok := retryAfter(resp.Header.Get("Retry-After")); ok {
			if after > r.p.MaxBackoff {
				return 0, false
			}
			d = after
		}
	}

	if deadline, ok := ctx.Deadline(); ok && d >= time.Until(deadline) {
		return 0, false
	}

	return d, true
}

func retryAfter(v string) (time.Duration, bool) {
	if v == "" {
		return 0, false
	}
	if s, err := strconv.ParseUint(v, 10, 64); err == nil {
		return time.Duration(min(s, uint64(math.MaxInt64/int64(time.Second)))) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0), true
	}

	return 0, false
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}

	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
