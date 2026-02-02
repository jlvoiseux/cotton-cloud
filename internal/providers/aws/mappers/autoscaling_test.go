package mappers

import (
	"testing"
)

func TestAutoScalingTargetCRUD(t *testing.T) {
	m := NewAutoScalingMapper()
	store := newTestStore()
	id := testIdentity()

	// Register scalable target
	_, err := m.Handle("RegisterScalableTarget", map[string]any{
		"ResourceId":        "service/my-cluster/Service-my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
		"MinCapacity":       float64(1),
		"MaxCapacity":       float64(4),
	}, store, id)
	if err != nil {
		t.Fatalf("RegisterScalableTarget error: %v", err)
	}

	// Describe scalable targets
	result, err := m.Handle("DescribeScalableTargets", map[string]any{
		"ServiceNamespace": "ecs",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeScalableTargets error: %v", err)
	}
	targets := result.(map[string]any)["ScalableTargets"].([]map[string]any)
	if len(targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(targets))
	}
	tgt := targets[0]
	if tgt["ResourceId"] != "service/my-cluster/Service-my-svc" {
		t.Errorf("ResourceId = %q", tgt["ResourceId"])
	}
	if tgt["MinCapacity"] != 1 {
		t.Errorf("MinCapacity = %v", tgt["MinCapacity"])
	}
	if tgt["MaxCapacity"] != 4 {
		t.Errorf("MaxCapacity = %v", tgt["MaxCapacity"])
	}
	if tgt["RoleARN"] == nil || tgt["RoleARN"] == "" {
		t.Error("RoleARN is empty")
	}

	// Update target
	_, err = m.Handle("RegisterScalableTarget", map[string]any{
		"ResourceId":        "service/my-cluster/Service-my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
		"MinCapacity":       float64(2),
		"MaxCapacity":       float64(8),
	}, store, id)
	if err != nil {
		t.Fatalf("RegisterScalableTarget update error: %v", err)
	}

	// Deregister
	_, err = m.Handle("DeregisterScalableTarget", map[string]any{
		"ResourceId":        "service/my-cluster/Service-my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
	}, store, id)
	if err != nil {
		t.Fatalf("DeregisterScalableTarget error: %v", err)
	}
}

func TestAutoScalingPolicyCRUD(t *testing.T) {
	m := NewAutoScalingMapper()
	store := newTestStore()
	id := testIdentity()

	// Register target first
	_, err := m.Handle("RegisterScalableTarget", map[string]any{
		"ResourceId":        "service/my-cluster/Service-my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
		"MinCapacity":       float64(1),
		"MaxCapacity":       float64(4),
	}, store, id)
	if err != nil {
		t.Fatalf("RegisterScalableTarget error: %v", err)
	}

	// Put scaling policy
	putResult, err := m.Handle("PutScalingPolicy", map[string]any{
		"PolicyName":        "cpu-policy",
		"ResourceId":        "service/my-cluster/Service-my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
		"PolicyType":        "TargetTrackingScaling",
		"TargetTrackingScalingPolicyConfiguration": map[string]any{
			"TargetValue":      float64(50),
			"ScaleInCooldown":  float64(60),
			"ScaleOutCooldown": float64(60),
			"PredefinedMetricSpecification": map[string]any{
				"PredefinedMetricType": "ECSServiceAverageCPUUtilization",
			},
		},
	}, store, id)
	if err != nil {
		t.Fatalf("PutScalingPolicy error: %v", err)
	}
	policyARN := putResult.(map[string]any)["PolicyARN"].(string)
	if policyARN == "" {
		t.Error("PolicyARN is empty")
	}

	// Describe scaling policies
	descResult, err := m.Handle("DescribeScalingPolicies", map[string]any{
		"ServiceNamespace": "ecs",
		"ResourceId":       "service/my-cluster/Service-my-svc",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeScalingPolicies error: %v", err)
	}
	policies := descResult.(map[string]any)["ScalingPolicies"].([]map[string]any)
	if len(policies) != 1 {
		t.Fatalf("expected 1 policy, got %d", len(policies))
	}
	pol := policies[0]
	if pol["PolicyName"] != "cpu-policy" {
		t.Errorf("PolicyName = %q", pol["PolicyName"])
	}
	cfg := pol["TargetTrackingScalingPolicyConfiguration"].(map[string]any)
	if cfg["TargetValue"] != float64(50) {
		t.Errorf("TargetValue = %v", cfg["TargetValue"])
	}

	// Delete policy
	_, err = m.Handle("DeleteScalingPolicy", map[string]any{
		"PolicyName":        "cpu-policy",
		"ResourceId":        "service/my-cluster/Service-my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteScalingPolicy error: %v", err)
	}

	// Deregister target
	_, err = m.Handle("DeregisterScalableTarget", map[string]any{
		"ResourceId":        "service/my-cluster/Service-my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
	}, store, id)
	if err != nil {
		t.Fatalf("DeregisterScalableTarget error: %v", err)
	}
}

func TestAutoScalingDescribeFiltering(t *testing.T) {
	m := NewAutoScalingMapper()
	store := newTestStore()
	id := testIdentity()

	// Register two targets
	for _, svc := range []string{"Service-server", "Service-client"} {
		_, err := m.Handle("RegisterScalableTarget", map[string]any{
			"ResourceId":        "service/cluster/" + svc,
			"ScalableDimension": "ecs:service:DesiredCount",
			"ServiceNamespace":  "ecs",
			"MinCapacity":       float64(1),
			"MaxCapacity":       float64(4),
		}, store, id)
		if err != nil {
			t.Fatalf("RegisterScalableTarget %s error: %v", svc, err)
		}
	}

	// Describe with ResourceIds filter
	result, err := m.Handle("DescribeScalableTargets", map[string]any{
		"ServiceNamespace": "ecs",
		"ResourceIds":      []any{"service/cluster/Service-server"},
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeScalableTargets error: %v", err)
	}
	targets := result.(map[string]any)["ScalableTargets"].([]map[string]any)
	if len(targets) != 1 {
		t.Fatalf("expected 1 target with filter, got %d", len(targets))
	}
	if targets[0]["ResourceId"] != "service/cluster/Service-server" {
		t.Errorf("ResourceId = %q", targets[0]["ResourceId"])
	}
}
