package mappers

import (
	"strings"
	"testing"
)

func TestECSClusterLifecycle(t *testing.T) {
	m := NewECSMapper()
	store := newTestStore()
	id := testIdentity()

	// Create cluster
	result, err := m.Handle("CreateCluster", map[string]any{
		"clusterName": "test-cluster",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateCluster error: %v", err)
	}
	cluster := result.(map[string]any)["cluster"].(map[string]any)
	if cluster["clusterName"] != "test-cluster" {
		t.Errorf("clusterName = %q", cluster["clusterName"])
	}
	if cluster["status"] != "ACTIVE" {
		t.Errorf("status = %q", cluster["status"])
	}
	clusterARN := cluster["clusterArn"].(string)
	if !strings.Contains(clusterARN, "cluster/test-cluster") {
		t.Errorf("ARN format wrong: %q", clusterARN)
	}
	if cluster["registeredContainerInstancesCount"] != 0 {
		t.Error("expected 0 registered instances")
	}

	// Describe clusters
	descResult, err := m.Handle("DescribeClusters", map[string]any{
		"clusters": []any{clusterARN},
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeClusters error: %v", err)
	}
	clusters := descResult.(map[string]any)["clusters"].([]map[string]any)
	if len(clusters) != 1 {
		t.Fatalf("expected 1 cluster, got %d", len(clusters))
	}
	if clusters[0]["clusterName"] != "test-cluster" {
		t.Error("wrong cluster returned")
	}

	// Describe by name
	descResult2, err := m.Handle("DescribeClusters", map[string]any{
		"clusters": []any{"test-cluster"},
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeClusters by name error: %v", err)
	}
	clusters2 := descResult2.(map[string]any)["clusters"].([]map[string]any)
	if len(clusters2) != 1 {
		t.Fatalf("expected 1 cluster by name, got %d", len(clusters2))
	}

	// Delete cluster
	delResult, err := m.Handle("DeleteCluster", map[string]any{
		"cluster": clusterARN,
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteCluster error: %v", err)
	}
	delCluster := delResult.(map[string]any)["cluster"].(map[string]any)
	if delCluster["status"] != "INACTIVE" {
		t.Errorf("deleted cluster status = %q, want INACTIVE", delCluster["status"])
	}
}

func TestECSTaskDefinitionRevisions(t *testing.T) {
	m := NewECSMapper()
	store := newTestStore()
	id := testIdentity()

	// Register task def revision 1
	result1, err := m.Handle("RegisterTaskDefinition", map[string]any{
		"family": "my-app",
		"cpu":    "256",
		"memory": "512",
		"containerDefinitions": []any{
			map[string]any{"name": "app", "image": "nginx:latest"},
		},
		"requiresCompatibilities": []any{"FARGATE"},
		"networkMode":             "awsvpc",
	}, store, id)
	if err != nil {
		t.Fatalf("RegisterTaskDefinition rev1 error: %v", err)
	}
	td1 := result1.(map[string]any)["taskDefinition"].(map[string]any)
	if td1["revision"] != 1 {
		t.Errorf("revision = %v, want 1", td1["revision"])
	}
	if td1["family"] != "my-app" {
		t.Errorf("family = %q", td1["family"])
	}
	arn1 := td1["taskDefinitionArn"].(string)
	if !strings.Contains(arn1, "task-definition/my-app:1") {
		t.Errorf("ARN format wrong: %q", arn1)
	}

	// Register task def revision 2
	result2, err := m.Handle("RegisterTaskDefinition", map[string]any{
		"family": "my-app",
		"cpu":    "512",
		"memory": "1024",
		"containerDefinitions": []any{
			map[string]any{"name": "app", "image": "nginx:1.25"},
		},
	}, store, id)
	if err != nil {
		t.Fatalf("RegisterTaskDefinition rev2 error: %v", err)
	}
	td2 := result2.(map[string]any)["taskDefinition"].(map[string]any)
	if td2["revision"] != 2 {
		t.Errorf("revision = %v, want 2", td2["revision"])
	}
	arn2 := td2["taskDefinitionArn"].(string)
	if !strings.Contains(arn2, "task-definition/my-app:2") {
		t.Errorf("ARN format wrong: %q", arn2)
	}

	// Describe by family:revision
	descResult, err := m.Handle("DescribeTaskDefinition", map[string]any{
		"taskDefinition": "my-app:1",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeTaskDefinition error: %v", err)
	}
	descTD := descResult.(map[string]any)["taskDefinition"].(map[string]any)
	if descTD["revision"] != 1 {
		t.Errorf("describe revision = %v, want 1", descTD["revision"])
	}

	// List task definitions
	listResult, err := m.Handle("ListTaskDefinitions", map[string]any{}, store, id)
	if err != nil {
		t.Fatalf("ListTaskDefinitions error: %v", err)
	}
	arns := listResult.(map[string]any)["taskDefinitionArns"].([]string)
	if len(arns) != 2 {
		t.Errorf("expected 2 task defs, got %d", len(arns))
	}

	// Deregister revision 1
	deregResult, err := m.Handle("DeregisterTaskDefinition", map[string]any{
		"taskDefinition": arn1,
	}, store, id)
	if err != nil {
		t.Fatalf("DeregisterTaskDefinition error: %v", err)
	}
	deregTD := deregResult.(map[string]any)["taskDefinition"].(map[string]any)
	if deregTD["status"] != "INACTIVE" {
		t.Errorf("deregistered status = %q", deregTD["status"])
	}

	// List should now return only 1
	listResult2, err := m.Handle("ListTaskDefinitions", map[string]any{}, store, id)
	if err != nil {
		t.Fatalf("ListTaskDefinitions after deregister error: %v", err)
	}
	arns2 := listResult2.(map[string]any)["taskDefinitionArns"].([]string)
	if len(arns2) != 1 {
		t.Errorf("expected 1 active task def, got %d", len(arns2))
	}
}

func TestECSServiceLifecycle(t *testing.T) {
	m := NewECSMapper()
	store := newTestStore()
	id := testIdentity()

	// Create cluster
	clusterResult, _ := m.Handle("CreateCluster", map[string]any{
		"clusterName": "my-cluster",
	}, store, id)
	clusterARN := clusterResult.(map[string]any)["cluster"].(map[string]any)["clusterArn"].(string)

	// Register task def
	tdResult, _ := m.Handle("RegisterTaskDefinition", map[string]any{
		"family": "web",
		"cpu":    "256",
		"memory": "512",
		"containerDefinitions": []any{
			map[string]any{"name": "web", "image": "nginx"},
		},
	}, store, id)
	tdARN := tdResult.(map[string]any)["taskDefinition"].(map[string]any)["taskDefinitionArn"].(string)

	// Create service
	svcResult, err := m.Handle("CreateService", map[string]any{
		"cluster":        clusterARN,
		"serviceName":    "web-svc",
		"taskDefinition": tdARN,
		"desiredCount":   float64(2),
		"launchType":     "FARGATE",
		"deploymentController": map[string]any{
			"type": "CODE_DEPLOY",
		},
		"healthCheckGracePeriodSeconds": float64(30),
	}, store, id)
	if err != nil {
		t.Fatalf("CreateService error: %v", err)
	}
	svc := svcResult.(map[string]any)["service"].(map[string]any)
	if svc["serviceName"] != "web-svc" {
		t.Errorf("serviceName = %q", svc["serviceName"])
	}
	if svc["status"] != "ACTIVE" {
		t.Errorf("status = %q", svc["status"])
	}
	if svc["desiredCount"] != 2 {
		t.Errorf("desiredCount = %v", svc["desiredCount"])
	}
	svcARN := svc["serviceArn"].(string)
	if !strings.Contains(svcARN, "service/my-cluster/web-svc") {
		t.Errorf("service ARN format wrong: %q", svcARN)
	}

	// Check deployments array
	deployments := svc["deployments"].([]any)
	if len(deployments) != 1 {
		t.Fatalf("expected 1 deployment, got %d", len(deployments))
	}
	dep := deployments[0].(map[string]any)
	if dep["status"] != "PRIMARY" {
		t.Errorf("deployment status = %q", dep["status"])
	}
	if dep["taskDefinition"] != tdARN {
		t.Errorf("deployment taskDefinition = %q", dep["taskDefinition"])
	}

	// Check deployment controller
	dc := svc["deploymentController"].(map[string]any)
	if dc["type"] != "CODE_DEPLOY" {
		t.Errorf("deploymentController.type = %q", dc["type"])
	}

	// Describe services
	descResult, err := m.Handle("DescribeServices", map[string]any{
		"cluster":  clusterARN,
		"services": []any{"web-svc"},
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeServices error: %v", err)
	}
	services := descResult.(map[string]any)["services"].([]map[string]any)
	if len(services) != 1 {
		t.Fatalf("expected 1 service, got %d", len(services))
	}
	if services[0]["status"] != "ACTIVE" {
		t.Errorf("describe status = %q", services[0]["status"])
	}
	descDeployments := services[0]["deployments"].([]any)
	if len(descDeployments) != 1 {
		t.Fatalf("expected 1 deployment in describe, got %d", len(descDeployments))
	}

	// Update service
	updateResult, err := m.Handle("UpdateService", map[string]any{
		"cluster":      clusterARN,
		"service":      "web-svc",
		"desiredCount": float64(3),
	}, store, id)
	if err != nil {
		t.Fatalf("UpdateService error: %v", err)
	}
	updatedSvc := updateResult.(map[string]any)["service"].(map[string]any)
	if updatedSvc["desiredCount"] != 3 {
		t.Errorf("updated desiredCount = %v", updatedSvc["desiredCount"])
	}

	// Delete service
	delResult, err := m.Handle("DeleteService", map[string]any{
		"cluster": clusterARN,
		"service": "web-svc",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteService error: %v", err)
	}
	delSvc := delResult.(map[string]any)["service"].(map[string]any)
	if delSvc["status"] != "INACTIVE" {
		t.Errorf("deleted service status = %q", delSvc["status"])
	}
}
