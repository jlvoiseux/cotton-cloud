package mappers

import (
	"testing"
)

func TestLogsGroupLifecycle(t *testing.T) {
	m := NewLogsMapper()
	store := newTestStore()
	id := testIdentity()

	// Create log group
	_, err := m.Handle("CreateLogGroup", map[string]any{
		"logGroupName": "/ecs/my-app",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateLogGroup error: %v", err)
	}

	// Describe log groups
	descResult, err := m.Handle("DescribeLogGroups", map[string]any{
		"logGroupNamePrefix": "/ecs/",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeLogGroups error: %v", err)
	}
	groups := descResult.(map[string]any)["logGroups"].([]map[string]any)
	if len(groups) != 1 {
		t.Fatalf("expected 1 log group, got %d", len(groups))
	}
	if groups[0]["logGroupName"] != "/ecs/my-app" {
		t.Errorf("logGroupName = %q", groups[0]["logGroupName"])
	}

	// Set retention
	_, err = m.Handle("PutRetentionPolicy", map[string]any{
		"logGroupName":    "/ecs/my-app",
		"retentionInDays": float64(30),
	}, store, id)
	if err != nil {
		t.Fatalf("PutRetentionPolicy error: %v", err)
	}

	// Verify retention
	descResult2, _ := m.Handle("DescribeLogGroups", map[string]any{
		"logGroupNamePrefix": "/ecs/",
	}, store, id)
	groups2 := descResult2.(map[string]any)["logGroups"].([]map[string]any)
	if groups2[0]["retentionInDays"] != 30 {
		t.Errorf("retentionInDays = %v", groups2[0]["retentionInDays"])
	}

	// Delete
	_, err = m.Handle("DeleteLogGroup", map[string]any{
		"logGroupName": "/ecs/my-app",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteLogGroup error: %v", err)
	}
}
