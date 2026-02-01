package resources

import (
	"errors"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestContainerCluster(t *testing.T) {
	s := newTestStore()
	cluster, err := s.Create("container-cluster", "my-cluster", map[string]any{
		"Name": "my-cluster",
	})
	if err != nil {
		t.Fatalf("Create cluster: %v", err)
	}
	if cluster.Status["State"] != "ACTIVE" {
		t.Errorf("State = %v, want ACTIVE", cluster.Status["State"])
	}
	if cluster.Outputs["RunningTasksCount"] != 0 {
		t.Errorf("RunningTasksCount = %v, want 0", cluster.Outputs["RunningTasksCount"])
	}
}

func TestTaskDefinitionRevision(t *testing.T) {
	s := newTestStore()

	td1, err := s.Create("task-definition", "td1", map[string]any{
		"Family":               "my-app",
		"ContainerDefinitions": []map[string]any{{"name": "web", "image": "nginx"}},
	})
	if err != nil {
		t.Fatalf("Create task def 1: %v", err)
	}
	if td1.Outputs["Revision"] != 1 {
		t.Errorf("Revision = %v, want 1", td1.Outputs["Revision"])
	}

	td2, err := s.Create("task-definition", "td2", map[string]any{
		"Family":               "my-app",
		"ContainerDefinitions": []map[string]any{{"name": "web", "image": "nginx:latest"}},
	})
	if err != nil {
		t.Fatalf("Create task def 2: %v", err)
	}
	if td2.Outputs["Revision"] != 2 {
		t.Errorf("Revision = %v, want 2", td2.Outputs["Revision"])
	}
}

func TestContainerServiceWithRefs(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	sub, _ := s.Create("subnet", "sub1", map[string]any{
		"NetworkRef": net.URN, "CIDRBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	})

	// Get the default SG created by network
	sgID := net.Outputs["DefaultSecurityGroupID"].(string)
	sgURN := core.FormatURN("security-group", sgID)

	cluster, _ := s.Create("container-cluster", "cluster1", map[string]any{"Name": "cluster1"})
	td, _ := s.Create("task-definition", "td1", map[string]any{
		"Family":               "web",
		"ContainerDefinitions": []map[string]any{{"name": "web", "image": "nginx"}},
	})

	svc, err := s.Create("container-service", "web-svc", map[string]any{
		"Name":              "web-svc",
		"ClusterRef":        cluster.URN,
		"TaskDefinitionRef": td.URN,
		"DesiredCount":      2,
		"SubnetRefs":        []string{sub.URN},
		"SecurityGroupRefs": []string{sgURN},
	})
	if err != nil {
		t.Fatalf("Create service: %v", err)
	}
	if svc.Status["State"] != "ACTIVE" {
		t.Errorf("State = %v, want ACTIVE", svc.Status["State"])
	}
	if svc.Outputs["RunningCount"] != 0 {
		t.Errorf("RunningCount = %v, want 0", svc.Outputs["RunningCount"])
	}
}

func TestContainerServiceMissingClusterRef(t *testing.T) {
	s := newTestStore()
	td, _ := s.Create("task-definition", "td1", map[string]any{
		"Family":               "web",
		"ContainerDefinitions": []map[string]any{{"name": "web", "image": "nginx"}},
	})

	_, err := s.Create("container-service", "svc1", map[string]any{
		"Name":              "svc1",
		"ClusterRef":        "urn:cotton:container-cluster/cluster-nonexist",
		"TaskDefinitionRef": td.URN,
	})
	if err == nil {
		t.Fatal("should fail with missing cluster ref")
	}
	var rnf *core.RefNotFoundError
	if !errors.As(err, &rnf) {
		t.Fatalf("expected RefNotFoundError, got %T: %v", err, err)
	}
}
