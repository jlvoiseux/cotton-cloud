package resources

import "github.com/jlvoiseux/cotton_cloud/internal/core"

func RegisterScalingTarget(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "scaling-target",
		IDPrefix: "scaletgt",
		SpecFields: []core.FieldDef{
			{Name: "ResourceID", Type: "string", Required: true},
			{Name: "ScalableDimension", Type: "string", Required: true},
			{Name: "ServiceNamespace", Type: "string", Required: true},
			{Name: "MinCapacity", Type: "int", Required: true},
			{Name: "MaxCapacity", Type: "int", Required: true},
		},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			if r.Outputs["RoleARN"] == nil {
				r.Outputs["RoleARN"] = "arn:aws:iam::123456789012:role/aws-service-role/ecs.application-autoscaling.amazonaws.com/AWSServiceRoleForApplicationAutoScaling_ECSService"
			}
		},
	})
}

func RegisterScalingPolicy(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "scaling-policy",
		IDPrefix: "scalepol",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ResourceID", Type: "string", Required: true},
			{Name: "ScalableDimension", Type: "string", Required: true},
			{Name: "ServiceNamespace", Type: "string", Required: true},
			{Name: "PolicyType", Type: "string", Required: false, Default: "TargetTrackingScaling"},
			{Name: "TargetTrackingConfig", Type: "map", Required: false},
		},
	})
}
