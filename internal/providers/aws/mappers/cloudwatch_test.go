package mappers

import (
	"testing"
)

func TestCloudWatchAlarmLifecycle(t *testing.T) {
	m := NewCloudWatchMapper()
	store := newTestStore()
	id := testIdentity()

	// Create alarm
	_, err := m.Handle("PutMetricAlarm", map[string]any{
		"AlarmName":          "high-cpu",
		"Namespace":          "AWS/ECS",
		"MetricName":         "CPUUtilization",
		"Statistic":          "Average",
		"Period":             "60",
		"EvaluationPeriods":  "2",
		"Threshold":          "80",
		"ComparisonOperator": "GreaterThanThreshold",
		"Dimensions": []any{
			map[string]any{"Name": "ClusterName", "Value": "my-cluster"},
		},
	}, store, id)
	if err != nil {
		t.Fatalf("PutMetricAlarm error: %v", err)
	}

	// Describe alarms
	descResult, err := m.Handle("DescribeAlarms", map[string]any{
		"AlarmNames": []any{"high-cpu"},
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeAlarms error: %v", err)
	}
	result := descResult.(*DescribeAlarmsResult)
	if len(result.MetricAlarms.Members) != 1 {
		t.Fatalf("expected 1 alarm, got %d", len(result.MetricAlarms.Members))
	}
	alarm := result.MetricAlarms.Members[0]
	if alarm.AlarmName != "high-cpu" {
		t.Errorf("AlarmName = %q", alarm.AlarmName)
	}
	if alarm.Namespace != "AWS/ECS" {
		t.Errorf("Namespace = %q", alarm.Namespace)
	}
	if alarm.StateValue != "INSUFFICIENT_DATA" {
		t.Errorf("StateValue = %q", alarm.StateValue)
	}

	// Delete alarms
	_, err = m.Handle("DeleteAlarms", map[string]any{
		"AlarmNames": []any{"high-cpu"},
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteAlarms error: %v", err)
	}

	// Verify deleted
	descResult2, _ := m.Handle("DescribeAlarms", map[string]any{}, store, id)
	result2 := descResult2.(*DescribeAlarmsResult)
	if len(result2.MetricAlarms.Members) != 0 {
		t.Errorf("expected 0 alarms after delete, got %d", len(result2.MetricAlarms.Members))
	}
}
