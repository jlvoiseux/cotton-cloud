package resources

import "github.com/jlvoiseux/cotton_cloud/internal/core"

func RegisterLogGroup(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "log-group",
		IDPrefix: "loggrp",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "RetentionDays", Type: "int", Required: false, Default: 0},
		},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			if r.Outputs["StoredBytes"] == nil {
				r.Outputs["StoredBytes"] = 0
			}
		},
	})
}

func RegisterMetricAlarm(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "metric-alarm",
		IDPrefix: "alarm",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "Namespace", Type: "string", Required: false},
			{Name: "MetricName", Type: "string", Required: false},
			{Name: "Statistic", Type: "string", Required: false},
			{Name: "Period", Type: "int", Required: false},
			{Name: "EvaluationPeriods", Type: "int", Required: false},
			{Name: "Threshold", Type: "int", Required: false},
			{Name: "ComparisonOperator", Type: "string", Required: false},
			{Name: "Dimensions", Type: "[]map", Required: false},
			{Name: "AlarmActions", Type: "[]string", Required: false},
		},
		StatusDefaults: map[string]any{"StateValue": "INSUFFICIENT_DATA"},
	})
}
