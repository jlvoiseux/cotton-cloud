package resources

import "testing"

func TestLogGroup(t *testing.T) {
	s := newTestStore()
	lg, err := s.Create("log-group", "my-log-group", map[string]any{"Name": "/ecs/my-app"})
	if err != nil {
		t.Fatalf("Create log-group: %v", err)
	}
	if lg.Outputs["StoredBytes"] != 0 {
		t.Errorf("StoredBytes = %v, want 0", lg.Outputs["StoredBytes"])
	}
}

func TestMetricAlarm(t *testing.T) {
	s := newTestStore()
	alarm, err := s.Create("metric-alarm", "my-alarm", map[string]any{
		"Name":               "high-cpu",
		"Namespace":          "AWS/ECS",
		"MetricName":         "CPUUtilization",
		"Statistic":          "Average",
		"Period":             60,
		"EvaluationPeriods":  3,
		"Threshold":          75,
		"ComparisonOperator": "GreaterThanThreshold",
	})
	if err != nil {
		t.Fatalf("Create alarm: %v", err)
	}
	if alarm.Status["StateValue"] != "INSUFFICIENT_DATA" {
		t.Errorf("StateValue = %v, want INSUFFICIENT_DATA", alarm.Status["StateValue"])
	}
}

func TestTopic(t *testing.T) {
	s := newTestStore()
	topic, err := s.Create("topic", "my-topic", map[string]any{"Name": "alerts"})
	if err != nil {
		t.Fatalf("Create topic: %v", err)
	}
	if topic.Outputs["DisplayName"] != "alerts" {
		t.Errorf("DisplayName = %v, want alerts", topic.Outputs["DisplayName"])
	}
	if topic.Outputs["Owner"] != "123456789012" {
		t.Errorf("Owner = %v, want 123456789012", topic.Outputs["Owner"])
	}
}

func TestBuildProject(t *testing.T) {
	s := newTestStore()
	_, err := s.Create("build-project", "build1", map[string]any{
		"Name":   "my-build",
		"Source": map[string]any{"type": "CODEPIPELINE"},
	})
	if err != nil {
		t.Fatalf("Create build-project: %v", err)
	}
}

func TestDeployApplicationAndGroup(t *testing.T) {
	s := newTestStore()
	app, err := s.Create("deploy-application", "app1", map[string]any{"Name": "my-app"})
	if err != nil {
		t.Fatalf("Create deploy-application: %v", err)
	}
	if app.Outputs["ApplicationID"] == nil {
		t.Error("ApplicationID should be set")
	}

	_, err = s.Create("deploy-group", "dg1", map[string]any{
		"Name":           "my-dg",
		"ApplicationRef": app.URN,
	})
	if err != nil {
		t.Fatalf("Create deploy-group: %v", err)
	}
}

func TestPipeline(t *testing.T) {
	s := newTestStore()
	pipe, err := s.Create("pipeline", "pipe1", map[string]any{
		"Name":   "my-pipeline",
		"Stages": []map[string]any{{"name": "Source"}, {"name": "Build"}},
	})
	if err != nil {
		t.Fatalf("Create pipeline: %v", err)
	}
	if pipe.Outputs["Version"] != 1 {
		t.Errorf("Version = %v, want 1", pipe.Outputs["Version"])
	}
}

func TestScalingTarget(t *testing.T) {
	s := newTestStore()
	target, err := s.Create("scaling-target", "st1", map[string]any{
		"ResourceID":        "service/my-cluster/my-svc",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
		"MinCapacity":       1,
		"MaxCapacity":       4,
	})
	if err != nil {
		t.Fatalf("Create scaling-target: %v", err)
	}
	if target.Outputs["RoleARN"] == nil {
		t.Error("RoleARN should be set")
	}
}

func TestScalingPolicy(t *testing.T) {
	s := newTestStore()
	_, err := s.Create("scaling-policy", "sp1", map[string]any{
		"Name":               "cpu-tracking",
		"ResourceID":         "service/my-cluster/my-svc",
		"ScalableDimension":  "ecs:service:DesiredCount",
		"ServiceNamespace":   "ecs",
		"TargetTrackingConfig": map[string]any{
			"TargetValue":                  75.0,
			"PredefinedMetricSpecification": map[string]any{"PredefinedMetricType": "ECSServiceAverageCPUUtilization"},
		},
	})
	if err != nil {
		t.Fatalf("Create scaling-policy: %v", err)
	}
}
