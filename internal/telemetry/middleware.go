package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type contextKey string

const awsInfoKey contextKey = "aws.info"

// AWSInfo holds mutable service/action info set by the AWS router during dispatch.
type AWSInfo struct {
	Service string
	Action  string
}

// WithAWSInfo places a mutable AWSInfo holder in the context for the AWS router to populate.
func WithAWSInfo(ctx context.Context) (context.Context, *AWSInfo) {
	info := &AWSInfo{}
	return context.WithValue(ctx, awsInfoKey, info), info
}

// GetAWSInfo retrieves the AWSInfo holder from the context.
func GetAWSInfo(ctx context.Context) *AWSInfo {
	if v, ok := ctx.Value(awsInfoKey).(*AWSInfo); ok {
		return v
	}
	return nil
}

// SetAWSInfo sets service and action on the AWSInfo holder in the context.
func SetAWSInfo(ctx context.Context, service, action string) {
	if info := GetAWSInfo(ctx); info != nil {
		info.Service = service
		info.Action = action
	}
}

var (
	requestCounter  metric.Int64Counter
	requestDuration metric.Float64Histogram
)

func init() {
	m := otel.Meter("cotton-cloud")
	var err error
	requestCounter, err = m.Int64Counter("http.server.request.count",
		metric.WithDescription("Total inbound HTTP requests"),
		metric.WithUnit("{request}"),
	)
	if err != nil {
		panic(err)
	}
	requestDuration, err = m.Float64Histogram("http.server.request.duration",
		metric.WithDescription("Request latency distribution"),
		metric.WithUnit("s"),
	)
	if err != nil {
		panic(err)
	}
}

type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

func Middleware(next http.Handler) http.Handler {
	tracer := otel.Tracer("cotton-cloud")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Extract W3C traceparent/tracestate
		propagator := otel.GetTextMapPropagator()
		ctx := propagator.Extract(r.Context(), propagation.HeaderCarrier(r.Header))

		// Place mutable AWSInfo holder in context
		ctx, awsInfo := WithAWSInfo(ctx)

		// Start server span
		spanName := fmt.Sprintf("HTTP %s", r.Method)
		ctx, span := tracer.Start(ctx, spanName, trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()

		start := time.Now()
		rw := &responseWriter{ResponseWriter: w, statusCode: 200}

		// Serve with trace context — the AWS router will call SetAWSInfo on the context
		next.ServeHTTP(rw, r.WithContext(ctx))

		duration := time.Since(start)

		// Read aws.service and aws.action (set by AWS router via the shared pointer)
		awsService := awsInfo.Service
		awsAction := awsInfo.Action

		// Rename span if AWS service/action available
		if awsService != "" && awsAction != "" {
			span.SetName(fmt.Sprintf("aws.%s.%s", awsService, awsAction))
		}

		// Set span attributes
		attrs := []attribute.KeyValue{
			attribute.String("http.method", r.Method),
			attribute.Int("http.status_code", rw.statusCode),
		}
		if awsService != "" {
			attrs = append(attrs, attribute.String("aws.service", awsService))
		}
		if awsAction != "" {
			attrs = append(attrs, attribute.String("aws.action", awsAction))
		}
		span.SetAttributes(attrs...)

		// Record metrics
		metricAttrs := metric.WithAttributes(attrs...)
		requestCounter.Add(ctx, 1, metricAttrs)
		requestDuration.Record(ctx, duration.Seconds(), metricAttrs)

		// Structured log line
		spanCtx := span.SpanContext()
		logAttrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", rw.statusCode,
			"duration_ms", duration.Milliseconds(),
		}
		if awsService != "" {
			logAttrs = append(logAttrs, "aws.service", awsService)
		}
		if awsAction != "" {
			logAttrs = append(logAttrs, "aws.action", awsAction)
		}
		if spanCtx.HasTraceID() {
			logAttrs = append(logAttrs, "trace_id", spanCtx.TraceID().String())
		}
		if spanCtx.HasSpanID() {
			logAttrs = append(logAttrs, "span_id", spanCtx.SpanID().String())
		}

		if rw.statusCode >= 500 {
			slog.ErrorContext(ctx, "request", logAttrs...)
		} else {
			slog.InfoContext(ctx, "request", logAttrs...)
		}
	})
}
