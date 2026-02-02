package resources

import (
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func RegisterContainerCluster(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "container-cluster",
		IDPrefix: "cluster",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
		},
		StatusDefaults: map[string]any{"State": "ACTIVE"},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			if r.Outputs["RunningTasksCount"] == nil {
				r.Outputs["RunningTasksCount"] = 0
			}
			if r.Outputs["PendingTasksCount"] == nil {
				r.Outputs["PendingTasksCount"] = 0
			}
		},
	})
}

func RegisterTaskDefinition(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "task-definition",
		IDPrefix: "taskdef",
		SpecFields: []core.FieldDef{
			{Name: "Family", Type: "string", Required: true},
			{Name: "CPU", Type: "string", Required: false},
			{Name: "Memory", Type: "string", Required: false},
			{Name: "NetworkMode", Type: "string", Required: false, Default: "awsvpc"},
			{Name: "RequiresCompatibilities", Type: "[]string", Required: false},
			{Name: "ExecutionRoleRef", Type: "ref", Required: false, RefType: "role"},
			{Name: "TaskRoleRef", Type: "ref", Required: false, RefType: "role"},
			{Name: "ContainerDefinitions", Type: "[]map", Required: true},
		},
		ComputeOutputs: taskDefComputeOutputs,
	})
}

func taskDefComputeOutputs(r *core.Resource, s core.ResourceStore) {
	if family, ok := r.Spec["Family"].(string); ok {
		key := fmt.Sprintf("taskdef:%s", family)
		rev := s.IncrementCounter(key)
		r.Outputs["Revision"] = rev
	}
}

func RegisterContainerService(reg *core.SchemaRegistry) {
	reg.Register(&core.ResourceSchema{
		Type:     "container-service",
		IDPrefix: "svc",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "ClusterRef", Type: "ref", Required: true, RefType: "container-cluster"},
			{Name: "TaskDefinitionRef", Type: "ref", Required: true, RefType: "task-definition"},
			{Name: "DesiredCount", Type: "int", Required: false, Default: 1},
			{Name: "LaunchType", Type: "string", Required: false, Default: "FARGATE"},
			{Name: "SubnetRefs", Type: "[]ref", Required: false, RefType: "subnet"},
			{Name: "SecurityGroupRefs", Type: "[]ref", Required: false, RefType: "security-group"},
			{Name: "TargetGroupRef", Type: "ref", Required: false, RefType: "target-group"},
			{Name: "ContainerName", Type: "string", Required: false},
			{Name: "ContainerPort", Type: "int", Required: false},
			{Name: "HealthCheckGracePeriod", Type: "int", Required: false, Default: 0},
		},
		StatusDefaults: map[string]any{"State": "ACTIVE"},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			if r.Outputs["RunningCount"] == nil {
				r.Outputs["RunningCount"] = 0
			}
		},
		OnCreate: serviceOnCreate,
		OnDelete: serviceOnDelete,
	})
}

func serviceOnCreate(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		return rt.StartService(r, s)
	}
	return nil
}

func serviceOnDelete(r *core.Resource, s core.ResourceStore) error {
	if rt := s.Runtime(); rt != nil {
		_ = rt.StopService(r, s) // error tolerance on delete
	}
	return nil
}
