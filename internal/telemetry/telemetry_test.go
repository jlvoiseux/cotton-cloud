package telemetry

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestInitEmptyEndpoint(t *testing.T) {
	shutdown, err := Init(context.Background(), "")
	if err != nil {
		t.Fatalf("Init with empty endpoint should not error: %v", err)
	}
	if shutdown == nil {
		t.Fatal("shutdown should not be nil")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("no-op shutdown should not error: %v", err)
	}

	// Verify no-op tracer provider is set
	tp := otel.GetTracerProvider()
	if _, ok := tp.(noop.TracerProvider); !ok {
		t.Fatal("expected noop TracerProvider when endpoint is empty")
	}
}

func TestInitWithEndpoint(t *testing.T) {
	// Use a bogus endpoint — we just verify providers are registered, no actual connection
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	shutdown, err := Init(ctx, "localhost:4317")
	if err != nil {
		t.Fatalf("Init with endpoint should not error: %v", err)
	}
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer shutCancel()
	defer shutdown(shutCtx)

	// Verify real tracer provider is set (not noop)
	tp := otel.GetTracerProvider()
	if _, ok := tp.(noop.TracerProvider); ok {
		t.Fatal("expected real TracerProvider when endpoint is set")
	}
}
