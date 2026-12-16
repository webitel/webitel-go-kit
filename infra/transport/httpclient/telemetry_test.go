package httpclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"

	"github.com/webitel/webitel-go-kit/infra/transport/egress"
)

func localPolicy() egress.Policy {
	return egress.Policy{Allow: []string{"127.0.0.1/32"}}
}

func setGlobals(t *testing.T, tp *sdktrace.TracerProvider, mp *sdkmetric.MeterProvider) {
	t.Helper()

	prevTP, prevMP, prevProp := otel.GetTracerProvider(), otel.GetMeterProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetMeterProvider(prevMP)
		otel.SetTextMapPropagator(prevProp)
	})
}

func TestTelemetry(t *testing.T) {
	tests := []struct {
		name      string
		opt       Option
		wantLeak  bool
		wantSpans int
	}{
		{"tenant", WithEgressPolicy(localPolicy()), false, 2},
		{"internal", WithInternalTargets(), true, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
			mp := sdkmetric.NewMeterProvider()
			setGlobals(t, tp, mp)

			var got http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got = r.Header.Clone()
			}))
			defer srv.Close()

			c, err := New(Config{}, tt.opt)
			require.NoError(t, err)

			ctx, span := tp.Tracer("test").Start(context.Background(), "parent")
			m, err := baggage.NewMember("tenant", "secret")
			require.NoError(t, err)
			b, err := baggage.New(m)
			require.NoError(t, err)
			ctx = baggage.ContextWithBaggage(ctx, b)

			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			resp, err := c.Do(req)
			require.NoError(t, err)
			_, _ = io.Copy(io.Discard, resp.Body)
			require.NoError(t, resp.Body.Close())
			span.End()

			if tt.wantLeak {
				assert.NotEmpty(t, got.Get("Traceparent"))
				assert.NotEmpty(t, got.Get("Baggage"))
			} else {
				assert.Empty(t, got.Get("Traceparent"))
				assert.Empty(t, got.Get("Baggage"))
			}
			assert.Len(t, rec.Ended(), tt.wantSpans)
		})
	}
}

func TestTelemetryNoMetrics(t *testing.T) {
	tests := []struct {
		name string
		opt  Option
		want bool
	}{
		{"tenant", WithEgressPolicy(localPolicy()), false},
		{"internal", WithInternalTargets(), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := sdkmetric.NewManualReader()
			setGlobals(t, sdktrace.NewTracerProvider(), sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))

			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			defer srv.Close()

			c, err := New(Config{}, tt.opt)
			require.NoError(t, err)
			resp, err := c.Get(srv.URL)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			var rm metricdata.ResourceMetrics
			require.NoError(t, reader.Collect(context.Background(), &rm))

			found := false
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name == "http.client.request.duration" {
						found = true
					}
				}
			}
			assert.Equal(t, tt.want, found)
		})
	}
}

func TestTelemetryRedactsURL(t *testing.T) {
	tests := []struct {
		name string
		opt  Option
	}{
		{"tenant", WithEgressPolicy(localPolicy())},
		{"internal", WithInternalTargets()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := tracetest.NewSpanRecorder()
			setGlobals(t, sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)), sdkmetric.NewMeterProvider())

			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			defer srv.Close()

			c, err := New(Config{}, tt.opt)
			require.NoError(t, err)
			resp, err := c.Get(srv.URL + "/verify?secret=s3cr3t&response=abc")
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			spans := rec.Ended()
			require.Len(t, spans, 1)

			var full []string
			for _, kv := range spans[0].Attributes() {
				if kv.Key == semconv.URLFullKey {
					full = append(full, kv.Value.AsString())
				}
			}
			assert.Equal(t, []string{srv.URL + "/verify?secret=REDACTED&response=REDACTED"}, full)
		})
	}
}
