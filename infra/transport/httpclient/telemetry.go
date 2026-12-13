package httpclient

import (
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
)

// traced records spans and metrics; tenant targets get spans only, so they see no trace context and add no metric labels.
func traced(next http.RoundTripper, o *options) http.RoundTripper {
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
