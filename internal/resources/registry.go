package resources

import (
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func RegisterContainerRegistry(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "container-registry",
		IDPrefix: "repo",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ImageTagMutability", Type: "string", Required: false, Default: "MUTABLE"},
		},
		ComputeOutputs: registryComputeOutputs,
	})
}

func registryComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if name, ok := r.Spec["Name"].(string); ok {
		r.Outputs["RepositoryURL"] = fmt.Sprintf("123456789012.dkr.ecr.us-east-1.amazonaws.com/%s", name)
	}
}
