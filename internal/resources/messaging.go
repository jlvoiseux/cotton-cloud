package resources

import "github.com/jlvoiseux/cotton_cloud/internal/core"

func RegisterTopic(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "topic",
		IDPrefix: "topic",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
		},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			if name, ok := r.Spec["Name"].(string); ok {
				r.Outputs["DisplayName"] = name
			}
			if r.Outputs["Owner"] == nil {
				r.Outputs["Owner"] = "123456789012"
			}
		},
	})
}
