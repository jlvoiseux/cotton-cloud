package runtime

import (
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestStartStopService(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	cfg := core.DefaultConfig()
	cfg.AppPortStart = 33000
	cfg.AppPortEnd = 33099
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

	store := core.NewStore(reg)
	store.SetRuntime(rm)

	// Create cluster
	cluster, err := store.Create("container-cluster", "test-cluster", map[string]any{
		"Name": "test-cluster",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create task definition
	taskDef, err := store.Create("task-definition", "test-task", map[string]any{
		"Family": "test-task",
		"ContainerDefinitions": []map[string]any{
			{
				"name":  "app",
				"image": "alpine:latest",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create service
	svc, err := store.Create("container-service", "test-svc", map[string]any{
		"Name":              "test-svc",
		"ClusterRef":        cluster.URN,
		"TaskDefinitionRef": taskDef.URN,
		"DesiredCount":      1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Start service
	err = rm.StartService(svc, store)
	if err != nil {
		t.Fatalf("StartService: %v", err)
	}

	// Verify container is running
	containers := rm.findServiceContainers("test-svc")
	if len(containers) == 0 {
		t.Fatal("expected at least 1 container")
	}

	// Verify running count
	if rc, ok := svc.Outputs["RunningCount"].(int); !ok || rc < 1 {
		t.Fatalf("expected RunningCount >= 1, got %v", svc.Outputs["RunningCount"])
	}

	// Stop service
	err = rm.StopService(svc, store)
	if err != nil {
		t.Fatalf("StopService: %v", err)
	}

	// Verify containers removed
	containers = rm.findServiceContainers("test-svc")
	if len(containers) != 0 {
		t.Fatalf("expected 0 containers after stop, got %d", len(containers))
	}

	if rc, ok := svc.Outputs["RunningCount"].(int); !ok || rc != 0 {
		t.Fatalf("expected RunningCount 0, got %v", svc.Outputs["RunningCount"])
	}
}
