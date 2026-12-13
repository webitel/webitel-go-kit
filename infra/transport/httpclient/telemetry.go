package httpclient

import (
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

// traced records spans and metrics; tenant targets get spans only, so they see no trace context and add no metric labels.
func traced(next http.RoundTripper, o *options) http.RoundTripper {
	next = &resendTripper{next: next}

	if o.egress == nil {
		return &tracedTripper{RoundTripper: otelhttp.NewTransport(next), next: next}
	}

	return &tracedTripper{
		RoundTripper: otelhttp.NewTransport(next,
			otelhttp.WithPropagators(propagation.NewCompositeTextMapPropagator()),
			otelhttp.WithMeterProvider(noop.NewMeterProvider()),
		),
		next: next,
	}
}

// tracedTripper adds CloseIdleConnections, which [otelhttp.Transport] lacks.
type tracedTripper struct {
	http.RoundTripper
	next http.RoundTripper
}

func (t *tracedTripper) CloseIdleConnections() { closeIdle(t.next) }

// resendTripper sets http.request.resend_count on the span of the request:
// the redirects that led to it plus the number of its retry.
type resendTripper struct {
	next http.RoundTripper
}

func (r *resendTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	n, _ := req.Context().Value(attemptKey{}).(int)
	for prev := req; prev != nil && prev.Response != nil; prev = prev.Response.Request {
		n++
	}
	if n > 0 {
		trace.SpanFromContext(req.Context()).SetAttributes(semconv.HTTPRequestResendCount(n))
	}

	return r.next.RoundTrip(req)
}

func (r *resendTripper) CloseIdleConnections() { closeIdle(r.next) }
