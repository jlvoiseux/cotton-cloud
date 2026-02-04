package runtime

import (
	"os/exec"
	"strings"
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
	if err := noop.CreateLoadBalancer(r, nil); err != nil {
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
	if err := rm.CreateLoadBalancer(r, nil); err != nil {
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

func TestShutdownCleansUpContainersAndNetworks(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	cfg := core.DefaultConfig()
	cfg.AppPortStart = 34000
	cfg.AppPortEnd = 34099
	rm := NewRuntimeManager(&cfg)

	reg := core.NewSchemaRegistry()
	reg.Register(&core.ResourceSchema{Type: "container-cluster", IDPrefix: "cluster"})
	reg.Register(&core.ResourceSchema{Type: "task-definition", IDPrefix: "taskdef",
		SpecFields: []core.FieldDef{
			{Name: "Family", Type: "string", Required: true},
			{Name: "ContainerDefinitions", Type: "[]map", Required: true},
		},
	})
	reg.Register(&core.ResourceSchema{Type: "container-service", IDPrefix: "svc",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ClusterRef", Type: "ref", Required: true, RefType: "container-cluster"},
			{Name: "TaskDefinitionRef", Type: "ref", Required: true, RefType: "task-definition"},
			{Name: "DesiredCount", Type: "int", Required: false, Default: 1},
		},
	})
	reg.Register(&core.ResourceSchema{Type: "network", IDPrefix: "net"})

	store := core.NewStore(reg)
	store.SetRuntime(rm)

	// Create a network
	net, err := store.Create("network", "shutdown-net", map[string]any{
		"CIDRBlock": "172.29.0.0/16",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rm.CreateNetwork(net); err != nil {
		t.Fatal(err)
	}

	// Create cluster + task def + service with container
	cluster, _ := store.Create("container-cluster", "shutdown-cluster", map[string]any{"Name": "shutdown-cluster"})
	taskDef, _ := store.Create("task-definition", "shutdown-task", map[string]any{
		"Family": "shutdown-task",
		"ContainerDefinitions": []map[string]any{
			{"name": "app", "image": "alpine:latest"},
		},
	})
	svc, _ := store.Create("container-service", "shutdown-svc", map[string]any{
		"Name":              "shutdown-svc",
		"ClusterRef":        cluster.URN,
		"TaskDefinitionRef": taskDef.URN,
		"DesiredCount":      1,
	})

	// Manually create and start a container
	id, err := createContainerWithCmd(rm.Containers, "cotton-shutdown-svc-0", "alpine:latest", "", nil,
		nil, map[string]string{"cotton.service": "shutdown-svc"}, "sleep", "60")
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	rm.Containers.StartContainer(id)

	// Verify container is running
	containers := rm.findServiceContainers("shutdown-svc")
	if len(containers) == 0 {
		t.Fatal("expected container before shutdown")
	}
	_ = svc // keep reference

	// Shutdown
	rm.Shutdown(store)

	// Verify container is removed
	containers = rm.findServiceContainers("shutdown-svc")
	if len(containers) != 0 {
		t.Fatalf("expected 0 containers after shutdown, got %d", len(containers))
	}

	// Verify network is removed
	out, _ := exec.Command("docker", "network", "ls", "--filter", "name=cotton-"+net.ID, "--format", "{{.Name}}").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("expected network removed after shutdown, found: %s", string(out))
	}
}

func TestCleanupOrphans(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	// Create orphaned container and network manually (with cotton.service label to simulate runtime-managed container)
	exec.Command("docker", "create", "--name", "cotton-orphan-test", "--label", "cotton.service=test", "alpine:latest", "sleep", "60").Run()
	defer exec.Command("docker", "rm", "-f", "cotton-orphan-test").Run()

	exec.Command("docker", "network", "create", "cotton-orphan-net-test").Run()
	defer exec.Command("docker", "network", "rm", "cotton-orphan-net-test").Run()

	// Verify they exist
	out, _ := exec.Command("docker", "ps", "-a", "--filter", "name=cotton-orphan-test", "-q").Output()
	if strings.TrimSpace(string(out)) == "" {
		t.Fatal("expected orphan container to exist before cleanup")
	}
	out, _ = exec.Command("docker", "network", "ls", "--filter", "name=cotton-orphan-net-test", "--format", "{{.Name}}").Output()
	if strings.TrimSpace(string(out)) == "" {
		t.Fatal("expected orphan network to exist before cleanup")
	}

	// Create a new RuntimeManager and call CleanupOrphans explicitly
	cfg := core.DefaultConfig()
	cfg.AppPortStart = 34100
	cfg.AppPortEnd = 34199
	rm := NewRuntimeManager(&cfg)
	rm.CleanupOrphans()

	// Verify container removed
	out, _ = exec.Command("docker", "ps", "-a", "--filter", "name=cotton-orphan-test", "-q").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("expected orphan container to be cleaned, still found: %s", string(out))
	}

	// Verify network removed
	out, _ = exec.Command("docker", "network", "ls", "--filter", "name=cotton-orphan-net-test", "--format", "{{.Name}}").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("expected orphan network to be cleaned, still found: %s", string(out))
	}
}
