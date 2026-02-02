package resources

import "github.com/jlvoiseux/cotton_cloud/internal/core"

func RegisterBucket(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "bucket",
		IDPrefix: "bucket",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ACL", Type: "string", Required: false, Default: "private"},
			{Name: "ForceDestroy", Type: "bool", Required: false, Default: false},
		},
	})
}

func RegisterTable(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "table",
		IDPrefix: "table",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "BillingMode", Type: "string", Required: false, Default: "PAY_PER_REQUEST"},
			{Name: "HashKey", Type: "string", Required: true},
			{Name: "RangeKey", Type: "string", Required: false},
			{Name: "Attributes", Type: "[]map", Required: false},
		},
		StatusDefaults: map[string]any{"TableStatus": "ACTIVE"},
		ComputeOutputs: tableComputeOutputs,
		OnCreate:       tableOnCreate,
		OnDelete:       tableOnDelete,
	})
}

func tableOnCreate(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		return rt.CreateTable(r)
	}
	return nil
}

func tableOnDelete(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		_ = rt.DeleteTable(r) // error tolerance on delete
	}
	return nil
}

func tableComputeOutputs(r *core.Resource, s core.ResourceStore) {
	var keySchema []map[string]any

	if hashKey, ok := r.Spec["HashKey"].(string); ok {
		keySchema = append(keySchema, map[string]any{
			"AttributeName": hashKey,
			"KeyType":       "HASH",
		})
	}
	if rangeKey, ok := r.Spec["RangeKey"].(string); ok && rangeKey != "" {
		keySchema = append(keySchema, map[string]any{
			"AttributeName": rangeKey,
			"KeyType":       "RANGE",
		})
	}

	r.Outputs["KeySchema"] = keySchema
	if r.Outputs["ItemCount"] == nil {
		r.Outputs["ItemCount"] = 0
	}
	if r.Outputs["TableSizeBytes"] == nil {
		r.Outputs["TableSizeBytes"] = 0
	}
}
