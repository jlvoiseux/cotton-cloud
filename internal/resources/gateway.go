package resources

import (
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func RegisterInternetGateway(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "internet-gateway",
		IDPrefix: "igw",
		SpecFields: []core.FieldDef{
			{Name: "NetworkRef", Type: "ref", Required: false, RefType: "network"},
		},
		StatusDefaults: map[string]any{"State": "detached"},
		ComputeOutputs: igwComputeOutputs,
	})
}

func igwComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if _, ok := r.Spec["NetworkRef"]; ok {
		r.Status["State"] = "available"
	} else {
		r.Status["State"] = "detached"
	}
}

func RegisterNATGateway(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "nat-gateway",
		IDPrefix: "nat",
		SpecFields: []core.FieldDef{
			{Name: "SubnetRef", Type: "ref", Required: true, RefType: "subnet"},
			{Name: "ElasticAddressRef", Type: "ref", Required: true, RefType: "elastic-address"},
		},
		StatusDefaults: map[string]any{"State": "available"},
		ComputeOutputs: natComputeOutputs,
	})
}

func natComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if eipURN, ok := r.Spec["ElasticAddressRef"].(string); ok {
		eip, err := s.Get(eipURN)
		if err == nil {
			if ip, ok := eip.Outputs["PublicIP"]; ok {
				r.Outputs["PublicIP"] = ip
			}
		}
	}
	if r.Outputs["NetworkInterfaceID"] == nil {
		r.Outputs["NetworkInterfaceID"] = core.GenerateID("eni")
	}
}

func RegisterElasticAddress(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "elastic-address",
		IDPrefix: "eip",
		SpecFields: []core.FieldDef{
			{Name: "Domain", Type: "string", Required: false, Default: "vpc"},
		},
		ComputeOutputs: eipComputeOutputs,
	})
}

func eipComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if r.Outputs["PublicIP"] == nil {
		// Synthesize a 10.x.x.x address from the ID
		b := []byte(r.ID)
		r.Outputs["PublicIP"] = fmt.Sprintf("10.%d.%d.%d", int(b[len(b)-3])%256, int(b[len(b)-2])%256, int(b[len(b)-1])%256)
	}
	if r.Outputs["AllocationID"] == nil {
		r.Outputs["AllocationID"] = core.GenerateID("eipalloc")
	}
}
