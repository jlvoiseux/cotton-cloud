package resources

import (
	"fmt"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func RegisterRole(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "role",
		IDPrefix: "role",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "AssumeRolePolicyDocument", Type: "string", Required: false},
			{Name: "Path", Type: "string", Required: false, Default: "/"},
			{Name: "MaxSessionDuration", Type: "int", Required: false, Default: 3600},
		},
		ComputeOutputs: roleComputeOutputs,
	})
}

func roleComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if r.Outputs["UniqueID"] == nil {
		r.Outputs["UniqueID"] = fmt.Sprintf("AROA%s", core.GenerateID("")[1:]) // AROA prefix
	}
	if r.Outputs["CreateDate"] == nil {
		r.Outputs["CreateDate"] = time.Now().UTC().Format(time.RFC3339)
	}
}

func RegisterPolicy(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "policy",
		IDPrefix: "pol",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "Description", Type: "string", Required: false},
			{Name: "PolicyDocument", Type: "string", Required: false},
			{Name: "Path", Type: "string", Required: false, Default: "/"},
		},
		ComputeOutputs: policyComputeOutputs,
	})
}

func policyComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if r.Outputs["DefaultVersionID"] == nil {
		r.Outputs["DefaultVersionID"] = "v1"
	}
	if r.Outputs["AttachmentCount"] == nil {
		r.Outputs["AttachmentCount"] = 0
	}
}

func RegisterPolicyBinding(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "policy-binding",
		IDPrefix: "bind",
		SpecFields: []core.FieldDef{
			{Name: "RoleRef", Type: "ref", Required: true, RefType: "role"},
			{Name: "PolicyRef", Type: "ref", Required: false, RefType: "policy"},
			{Name: "PolicyARN", Type: "string", Required: false},
		},
	})
}
