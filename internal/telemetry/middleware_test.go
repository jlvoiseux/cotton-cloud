package telemetry

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMiddlewareEmitsLogFields(t *testing.T) {
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SetAWSInfo(r.Context(), "ec2", "CreateVpc")
		w.WriteHeader(200)
	})

	handler := Middleware(inner)
	req := httptest.NewRequest("POST", "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	output := buf.String()
	for _, field := range []string{"method=POST", "status=200", "duration_ms=", "aws.service=ec2", "aws.action=CreateVpc"} {
		if !bytes.Contains([]byte(output), []byte(field)) {
			t.Errorf("log output missing field %q, got: %s", field, output)
		}
	}
}

func TestMiddlewareNoOtelNoError(t *testing.T) {
	// Init with empty endpoint (no-op OTel)
	Init(nil, "")

	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	})

	handler := Middleware(inner)
	req := httptest.NewRequest("GET", "/test", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != 200 {
		t.Errorf("expected 200, got %d", rr.Code)
	}

	output := buf.String()
	if !bytes.Contains([]byte(output), []byte("method=GET")) {
		t.Errorf("log output missing method field, got: %s", output)
	}
}

func TestMiddleware5xxUsesErrorLog(t *testing.T) {
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	})

	handler := Middleware(inner)
	req := httptest.NewRequest("POST", "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	output := buf.String()
	if !bytes.Contains([]byte(output), []byte("level=ERROR")) {
		t.Errorf("expected ERROR level for 5xx, got: %s", output)
	}
}

func TestAWSInfoContextPropagation(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SetAWSInfo(r.Context(), "ecs", "CreateCluster")
		info := GetAWSInfo(r.Context())
		if info == nil {
			t.Fatal("AWSInfo should be in context")
		}
		if info.Service != "ecs" {
			t.Errorf("expected service=ecs, got %s", info.Service)
		}
		if info.Action != "CreateCluster" {
			t.Errorf("expected action=CreateCluster, got %s", info.Action)
		}
	})

	handler := Middleware(inner)
	req := httptest.NewRequest("POST", "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
}

func TestMiddlewareWithoutAWSInfo(t *testing.T) {
	var buf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	})

	handler := Middleware(inner)
	req := httptest.NewRequest("GET", "/health", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	output := buf.String()
	// Should not contain aws.service since none was set
	if bytes.Contains([]byte(output), []byte("aws.service=")) {
		t.Errorf("should not contain aws.service when not set, got: %s", output)
	}
}
