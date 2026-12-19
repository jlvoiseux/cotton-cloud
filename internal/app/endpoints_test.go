package app

import (
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/server"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Headlamp is listed at its proxy on the Mac, and at the container on VPC
// networks.
func TestEndpointsListHeadlamp(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	cfg := Config{Instance: "t", HeadlampPort: 4573, DataDir: t.TempDir()}
	a := &App{Config: cfg, Store: st, Regional: &regional.Set{Instance: "t", Services: map[string]regional.Service{}},
		Server: server.New("127.0.0.1:4566", nil), S3Proxy: server.New("127.0.0.1:4567", nil),
		HeadlampProxy: server.New("127.0.0.1:4573", nil)}
	a.headlamp = headlampService(cfg)
	a.Regional.Services["headlamp"] = a.headlamp.Service()
	a.Regional.Ensure(st)
	st.UpdateStatus(regional.Kind, "headlamp", store.StatusUpdate{Phase: store.PhaseActive,
		Status: regional.Status{HostEndpoint: "http://localhost:55123", NetworkEndpoint: "http://headlamp.cotton.internal:4466"}})

	e := a.Endpoints()
	hl, ok := e.Services["headlamp"]
	if !ok || hl.Host != "http://127.0.0.1:4573" || hl.Network != "http://headlamp.cotton.internal:4466" || !hl.Ready {
		t.Errorf("headlamp = %+v", hl)
	}

	if headlampService(Config{HeadlampPort: -1}) != nil {
		t.Error("-headlamp-port -1 still runs Headlamp")
	}
}
