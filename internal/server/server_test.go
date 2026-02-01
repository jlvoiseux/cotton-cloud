package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
)

type testProvider struct{}

func (p *testProvider) Name() string { return "test" }
func (p *testProvider) HTTPHandler(store *core.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
}

func TestServerStartAndStop(t *testing.T) {
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	srv := New(store, &testProvider{}, 0) // port 0 = random
	// Use a specific high port to avoid conflicts
	srv.httpServer.Addr = ":0"

	if err := srv.Start(); err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown() error: %v", err)
	}
}
