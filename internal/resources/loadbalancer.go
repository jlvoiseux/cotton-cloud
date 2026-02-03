package resources

import (
	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func RegisterLoadBalancer(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "load-balancer",
		IDPrefix: "lb",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "Scheme", Type: "string", Required: false, Default: "internet-facing"},
			{Name: "Type", Type: "string", Required: false, Default: "application"},
			{Name: "SubnetRefs", Type: "[]ref", Required: true, RefType: "subnet"},
			{Name: "SecurityGroupRefs", Type: "[]ref", Required: false, RefType: "security-group"},
			{Name: "EnableHTTP2", Type: "bool", Required: false, Default: true},
			{Name: "IdleTimeout", Type: "int", Required: false, Default: 60},
		},
		StatusDefaults: map[string]any{"State": "active"},
		ComputeOutputs: lbComputeOutputs,
		OnCreate:       lbOnCreate,
		OnDelete:       lbOnDelete,
	})
}

func lbOnCreate(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		return rt.CreateLoadBalancer(r, s)
	}
	return nil
}

func lbOnDelete(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		_ = rt.DeleteLoadBalancer(r) // error tolerance on delete
	}
	return nil
}

func lbComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if r.Outputs["CanonicalHostedZoneID"] == nil {
		r.Outputs["CanonicalHostedZoneID"] = "Z35SXDOTRQ7X7K"
	}
}

func RegisterTargetGroup(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "target-group",
		IDPrefix: "tg",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "Port", Type: "int", Required: true},
			{Name: "Protocol", Type: "string", Required: true},
			{Name: "NetworkRef", Type: "ref", Required: true, RefType: "network"},
			{Name: "TargetType", Type: "string", Required: false, Default: "ip"},
			{Name: "HealthCheck", Type: "map", Required: false},
			{Name: "DeregistrationDelay", Type: "int", Required: false, Default: 300},
		},
	})
}

func RegisterListener(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "listener",
		IDPrefix: "listener",
		SpecFields: []core.FieldDef{
			{Name: "LoadBalancerRef", Type: "ref", Required: true, RefType: "load-balancer"},
			{Name: "Port", Type: "int", Required: true},
			{Name: "Protocol", Type: "string", Required: true},
			{Name: "DefaultActions", Type: "[]map", Required: true},
		},
		OnCreate: listenerOnCreate,
	})
}

func listenerOnCreate(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		return rt.ConfigureListener(r, s)
	}
	return nil
}
