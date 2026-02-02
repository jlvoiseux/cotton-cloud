package runtime

import (
	"os/exec"
	"strings"
	"testing"
	"time"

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

func TestStatusLoopLogCollection(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	cfg := core.DefaultConfig()
	cfg.AppPortStart = 33200
	cfg.AppPortEnd = 33299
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

	cluster, err := store.Create("container-cluster", "log-test-cluster", map[string]any{
		"Name": "log-test-cluster",
	})
	if err != nil {
		t.Fatal(err)
	}

	taskDef, err := store.Create("task-definition", "log-test-task", map[string]any{
		"Family": "log-test-task",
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

	svc, err := store.Create("container-service", "log-test-svc", map[string]any{
		"Name":              "log-test-svc",
		"ClusterRef":        cluster.URN,
		"TaskDefinitionRef": taskDef.URN,
		"DesiredCount":      1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create a container that produces stdout output
	name := "cotton-log-test-svc-0"
	id, err := createContainerWithCmd(rm.Containers, name, "alpine:latest", "", nil,
		nil, map[string]string{"cotton.service": "log-test-svc"}, "sh", "-c", "echo hello-from-container && sleep 60")
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	defer rm.Containers.RemoveContainer(id)

	if err := rm.Containers.StartContainer(id); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}
	defer rm.Containers.StopContainer(id, 2)

	// Set initial RunningCount so we can observe the loop updating it
	svc.Outputs["RunningCount"] = 0

	// Wait a moment for container to produce output
	time.Sleep(1 * time.Second)

	// Run one cycle of the status loop directly
	rm.logSince = make(map[string]time.Time)
	rm.collectLogsAndUpdateStatus(store)

	// Verify RunningCount was updated
	rc, ok := svc.Outputs["RunningCount"].(int)
	if !ok || rc != 1 {
		t.Fatalf("expected RunningCount=1, got %v", svc.Outputs["RunningCount"])
	}

	// Verify logs were collected (logSince should be updated for the container)
	if len(rm.logSince) == 0 {
		t.Fatal("expected logSince to be updated after log collection")
	}
}

func TestStatusLoopRunningCountUpdate(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	cfg := core.DefaultConfig()
	cfg.AppPortStart = 33300
	cfg.AppPortEnd = 33399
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

	cluster, err := store.Create("container-cluster", "rc-test-cluster", map[string]any{
		"Name": "rc-test-cluster",
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = store.Create("task-definition", "rc-test-task", map[string]any{
		"Family": "rc-test-task",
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

	svc, err := store.Create("container-service", "rc-test-svc", map[string]any{
		"Name":              "rc-test-svc",
		"ClusterRef":        cluster.URN,
		"TaskDefinitionRef": cluster.URN, // not used by status loop
		"DesiredCount":      1,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create and start a container
	name := "cotton-rc-test-svc-0"
	id, err := createContainerWithCmd(rm.Containers, name, "alpine:latest", "", nil,
		nil, map[string]string{"cotton.service": "rc-test-svc"}, "sleep", "60")
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	defer rm.Containers.RemoveContainer(id)

	if err := rm.Containers.StartContainer(id); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}

	rm.logSince = make(map[string]time.Time)

	// Run status loop cycle — should detect running container
	rm.collectLogsAndUpdateStatus(store)

	rc, _ := svc.Outputs["RunningCount"].(int)
	if rc != 1 {
		t.Fatalf("expected RunningCount=1 while running, got %d", rc)
	}

	// Verify cluster count
	clusterRC, _ := cluster.Outputs["RunningTasksCount"].(int)
	if clusterRC != 1 {
		t.Fatalf("expected cluster RunningTasksCount=1, got %d", clusterRC)
	}

	// Stop container externally
	exec.Command("docker", "stop", "-t", "2", id).Run()

	// Run another cycle — should detect stopped container
	rm.collectLogsAndUpdateStatus(store)

	rc, _ = svc.Outputs["RunningCount"].(int)
	if rc != 0 {
		t.Fatalf("expected RunningCount=0 after stop, got %d", rc)
	}

	clusterRC, _ = cluster.Outputs["RunningTasksCount"].(int)
	if clusterRC != 0 {
		t.Fatalf("expected cluster RunningTasksCount=0 after stop, got %d", clusterRC)
	}

	// Cleanup
	rm.Containers.RemoveContainer(id)
}

func TestContainerLogs(t *testing.T) {
	if !dockerAvailable() {
		t.Skip("Docker not available")
	}

	ports := NewPortAllocator(33400, 33499)
	cr := NewContainerRuntime("", ports)

	name := "cotton-test-logs"
	id, err := createContainerWithCmd(cr, name, "alpine:latest", "", nil,
		nil, nil, "sh", "-c", "echo test-log-output && sleep 60")
	if err != nil {
		t.Fatalf("CreateContainer: %v", err)
	}
	defer cr.RemoveContainer(id)

	if err := cr.StartContainer(id); err != nil {
		t.Fatalf("StartContainer: %v", err)
	}
	defer cr.StopContainer(id, 2)

	time.Sleep(1 * time.Second)

	logs, err := cr.ContainerLogs(id, "")
	if err != nil {
		t.Fatalf("ContainerLogs: %v", err)
	}

	if !strings.Contains(logs, "test-log-output") {
		t.Fatalf("expected logs to contain 'test-log-output', got: %s", logs)
	}
}
