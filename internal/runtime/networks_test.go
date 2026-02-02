package runtime

import (
	"encoding/json"
	"os/exec"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func dockerAvailable() bool {
	return exec.Command("docker", "info").Run() == nil
}

func TestCreateAndDeleteNetwork(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	cfg := core.DefaultConfig()
	rm := &RuntimeManager{
		LBPorts:  NewPortAllocator(cfg.LBPortStart, cfg.LBPortEnd),
		AppPorts: NewPortAllocator(cfg.AppPortStart, cfg.AppPortEnd),
		Config:   &cfg,
		docker:   true,
	}

	r := &core.Resource{
		ID:   "test-net-001",
		Spec: map[string]any{"CIDRBlock": "172.31.0.0/16"},
	}

	// Create network
	if err := rm.CreateNetwork(r); err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}

	// Verify network exists via docker inspect
	out, err := exec.Command("docker", "network", "inspect", "cotton-test-net-001").Output()
	if err != nil {
		t.Fatalf("network not found after create: %v", err)
	}

	// Verify subnet
	var networks []map[string]any
	if err := json.Unmarshal(out, &networks); err != nil {
		t.Fatalf("failed to parse inspect output: %v", err)
	}
	if len(networks) == 0 {
		t.Fatal("no network in inspect output")
	}
	ipam, _ := networks[0]["IPAM"].(map[string]any)
	configs, _ := ipam["Config"].([]any)
	if len(configs) == 0 {
		t.Fatal("no IPAM config")
	}
	cfg0, _ := configs[0].(map[string]any)
	subnet, _ := cfg0["Subnet"].(string)
	if subnet != "172.31.0.0/16" {
		t.Fatalf("expected subnet 172.31.0.0/16, got %s", subnet)
	}

	// Delete network
	if err := rm.DeleteNetwork(r); err != nil {
		t.Fatalf("DeleteNetwork: %v", err)
	}

	// Verify network is gone
	err = exec.Command("docker", "network", "inspect", "cotton-test-net-001").Run()
	if err == nil {
		t.Fatal("network still exists after delete")
	}
}

func TestDeleteNetworkTolerant(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	cfg := core.DefaultConfig()
	rm := &RuntimeManager{
		LBPorts:  NewPortAllocator(cfg.LBPortStart, cfg.LBPortEnd),
		AppPorts: NewPortAllocator(cfg.AppPortStart, cfg.AppPortEnd),
		Config:   &cfg,
		docker:   true,
	}

	r := &core.Resource{
		ID:   "nonexistent-net",
		Spec: map[string]any{"CIDRBlock": "10.0.0.0/16"},
	}

	// Delete of nonexistent network should not error (tolerance)
	if err := rm.DeleteNetwork(r); err != nil {
		t.Fatalf("DeleteNetwork should tolerate missing network: %v", err)
	}
}

func TestCreateNetworkNoDocker(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.NoRuntime = true
	rm := &RuntimeManager{
		LBPorts:  NewPortAllocator(cfg.LBPortStart, cfg.LBPortEnd),
		AppPorts: NewPortAllocator(cfg.AppPortStart, cfg.AppPortEnd),
		Config:   &cfg,
		docker:   false,
	}

	r := &core.Resource{
		ID:   "test-net-002",
		Spec: map[string]any{"CIDRBlock": "10.0.0.0/16"},
	}

	// Should be no-op when Docker is unavailable
	if err := rm.CreateNetwork(r); err != nil {
		t.Fatalf("CreateNetwork should no-op without Docker: %v", err)
	}
	if err := rm.DeleteNetwork(r); err != nil {
		t.Fatalf("DeleteNetwork should no-op without Docker: %v", err)
	}
}
