package integration

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
	"github.com/jlvoiseux/cotton_cloud/internal/server"
)

type stubProvider struct{}

func (p *stubProvider) Name() string { return "stub" }
func (p *stubProvider) HTTPHandler(store *core.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
		w.Write([]byte("not implemented"))
	})
}

func startTestServer(t *testing.T) (string, func()) {
	t.Helper()
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	// Find a free port
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	srv := server.New(store, &stubProvider{}, port)
	if err := srv.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}

	// Wait for server to be ready
	time.Sleep(50 * time.Millisecond)

	addr := fmt.Sprintf("http://localhost:%d", port)
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}
	return addr, cleanup
}

func TestHTTPServerResponds(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	resp, err := http.Post(addr+"/", "application/x-www-form-urlencoded", nil)
	if err != nil {
		t.Fatalf("HTTP POST: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501. body: %s", resp.StatusCode, body)
	}
}
