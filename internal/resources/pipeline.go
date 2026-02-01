package resources

import "github.com/jlvoiseux/cotton_cloud/internal/core"

func RegisterBuildProject(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "build-project",
		IDPrefix: "build",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ServiceRoleRef", Type: "ref", Required: false, RefType: "role"},
			{Name: "Source", Type: "map", Required: false},
			{Name: "Artifacts", Type: "map", Required: false},
			{Name: "Environment", Type: "map", Required: false},
			{Name: "BuildTimeout", Type: "int", Required: false, Default: 60},
			{Name: "LogsConfig", Type: "map", Required: false},
		},
	})
}

func RegisterDeployApplication(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "deploy-application",
		IDPrefix: "deploy",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ComputePlatform", Type: "string", Required: false, Default: "ECS"},
		},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			if r.Outputs["ApplicationID"] == nil {
				r.Outputs["ApplicationID"] = core.GenerateID("app")
			}
		},
	})
}

func RegisterDeployGroup(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "deploy-group",
		IDPrefix: "dg",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ApplicationRef", Type: "ref", Required: true, RefType: "deploy-application"},
			{Name: "ServiceRoleRef", Type: "ref", Required: false, RefType: "role"},
			{Name: "DeploymentStyle", Type: "map", Required: false},
			{Name: "BlueGreenConfig", Type: "map", Required: false},
			{Name: "AutoRollbackConfig", Type: "map", Required: false},
			{Name: "ECSServices", Type: "[]map", Required: false},
			{Name: "LoadBalancerInfo", Type: "map", Required: false},
			{Name: "TriggerConfigs", Type: "[]map", Required: false},
			{Name: "DeploymentConfigName", Type: "string", Required: false},
		},
	})
}

func RegisterPipeline(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "pipeline",
		IDPrefix: "pipe",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "RoleRef", Type: "ref", Required: false, RefType: "role"},
			{Name: "ArtifactStore", Type: "map", Required: false},
			{Name: "Stages", Type: "[]map", Required: false},
		},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			if r.Outputs["Version"] == nil {
				r.Outputs["Version"] = 1
			}
		},
	})
}
