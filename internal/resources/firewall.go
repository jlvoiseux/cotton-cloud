package resources

import (
	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func RegisterSecurityGroup(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "security-group",
		IDPrefix: "sg",
		SpecFields: []core.FieldDef{
			{Name: "NetworkRef", Type: "ref", Required: true, RefType: "network"},
			{Name: "Description", Type: "string", Required: false},
			{Name: "IngressRules", Type: "[]map", Required: false},
			{Name: "EgressRules", Type: "[]map", Required: false},
			{Name: "IsDefault", Type: "bool", Required: false, Default: false},
		},
		ComputeOutputs: sgComputeOutputs,
	})
}

func sgComputeOutputs(r *core.Resource, s core.ResourceStore) {
	var ruleIDs []string

	if ingress, ok := r.Spec["IngressRules"].([]map[string]any); ok {
		for range ingress {
			ruleIDs = append(ruleIDs, core.GenerateID("sgr"))
		}
	}
	if egress, ok := r.Spec["EgressRules"].([]map[string]any); ok {
		for range egress {
			ruleIDs = append(ruleIDs, core.GenerateID("sgr"))
		}
	}

	if len(ruleIDs) > 0 {
		r.Outputs["RuleIDs"] = ruleIDs
	}
}
