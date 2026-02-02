package runtime

import (
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestNoOpRuntimeMethods(t *testing.T) {
	noop := &NoOpRuntime{}
	r := &core.Resource{}

	if err := noop.CreateNetwork(r); err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	if err := noop.DeleteNetwork(r); err != nil {
		t.Fatalf("DeleteNetwork: %v", err)
	}
	if err := noop.StartService(r, nil); err != nil {
		t.Fatalf("StartService: %v", err)
	}
	if err := noop.ReconcileService(r, nil); err != nil {
		t.Fatalf("ReconcileService: %v", err)
	}
	if err := noop.StopService(r, nil); err != nil {
		t.Fatalf("StopService: %v", err)
	}
	if err := noop.CreateLoadBalancer(r); err != nil {
		t.Fatalf("CreateLoadBalancer: %v", err)
	}
	if err := noop.DeleteLoadBalancer(r); err != nil {
		t.Fatalf("DeleteLoadBalancer: %v", err)
	}
	if err := noop.ConfigureListener(r, nil); err != nil {
		t.Fatalf("ConfigureListener: %v", err)
	}
	if err := noop.CreateTable(r); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	if err := noop.DeleteTable(r); err != nil {
		t.Fatalf("DeleteTable: %v", err)
	}
}

func TestNoOpImplementsRuntimeHook(t *testing.T) {
	var _ core.RuntimeHook = (*NoOpRuntime)(nil)
}

func TestRuntimeManagerImplementsRuntimeHook(t *testing.T) {
	var _ core.RuntimeHook = (*RuntimeManager)(nil)
}

func TestNewRuntimeManagerNoRuntime(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.NoRuntime = true
	cfg.LBPortStart = 30000
	cfg.LBPortEnd = 30099
	cfg.AppPortStart = 31000
	cfg.AppPortEnd = 31099

	rm := NewRuntimeManager(&cfg)

	if rm.DockerAvailable() {
		t.Fatal("expected Docker unavailable with --no-runtime")
	}
	if rm.LBPorts == nil {
		t.Fatal("expected LBPorts allocator")
	}
	if rm.AppPorts == nil {
		t.Fatal("expected AppPorts allocator")
	}
}

func TestRuntimeManagerMethodsReturnNil(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.NoRuntime = true
	rm := NewRuntimeManager(&cfg)
	r := &core.Resource{}

	if err := rm.CreateNetwork(r); err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	if err := rm.DeleteNetwork(r); err != nil {
		t.Fatalf("DeleteNetwork: %v", err)
	}
	if err := rm.StartService(r, nil); err != nil {
		t.Fatalf("StartService: %v", err)
	}
	if err := rm.ReconcileService(r, nil); err != nil {
		t.Fatalf("ReconcileService: %v", err)
	}
	if err := rm.StopService(r, nil); err != nil {
		t.Fatalf("StopService: %v", err)
	}
	if err := rm.CreateLoadBalancer(r); err != nil {
		t.Fatalf("CreateLoadBalancer: %v", err)
	}
	if err := rm.DeleteLoadBalancer(r); err != nil {
		t.Fatalf("DeleteLoadBalancer: %v", err)
	}
	if err := rm.ConfigureListener(r, nil); err != nil {
		t.Fatalf("ConfigureListener: %v", err)
	}
	if err := rm.CreateTable(r); err != nil {
		t.Fatalf("CreateTable: %v", err)
	}
	if err := rm.DeleteTable(r); err != nil {
		t.Fatalf("DeleteTable: %v", err)
	}
}

func TestStoreRuntimeAccessor(t *testing.T) {
	reg := core.NewSchemaRegistry()
	store := core.NewStore(reg)

	if store.Runtime() != nil {
		t.Fatal("expected nil runtime before SetRuntime")
	}

	noop := &NoOpRuntime{}
	store.SetRuntime(noop)

	if store.Runtime() == nil {
		t.Fatal("expected non-nil runtime after SetRuntime")
	}
	if store.Runtime() != noop {
		t.Fatal("expected same runtime instance")
	}
}
