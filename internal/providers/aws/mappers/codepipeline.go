package mappers

import (
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type CodePipelineMapper struct{}

func NewCodePipelineMapper() *CodePipelineMapper {
	return &CodePipelineMapper{}
}

func (m *CodePipelineMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreatePipeline":
		return m.createPipeline(params, store, id)
	case "GetPipeline":
		return m.getPipeline(params, store, id)
	case "UpdatePipeline":
		return m.updatePipeline(params, store, id)
	case "DeletePipeline":
		return m.deletePipeline(params, store)
	case "ListTagsForResource":
		return m.listTagsForResource(params, store)
	default:
		return nil, fmt.Errorf("CodePipeline action not implemented: %s", action)
	}
}

func (m *CodePipelineMapper) createPipeline(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	pipeline, _ := params["pipeline"].(map[string]any)
	if pipeline == nil {
		return nil, &core.InvalidParameterError{Field: "pipeline", Message: "pipeline is required"}
	}

	name, _ := pipeline["name"].(string)
	if name == "" {
		return nil, &core.InvalidParameterError{Field: "name", Message: "pipeline name is required"}
	}

	spec := map[string]any{"Name": name}

	if roleArn, ok := pipeline["roleArn"].(string); ok {
		roleR, err := store.GetByProviderARN("aws", roleArn)
		if err == nil {
			spec["RoleRef"] = roleR.URN
		}
	}
	if v, ok := pipeline["artifactStore"].(map[string]any); ok {
		spec["ArtifactStore"] = v
	}
	if stages, ok := pipeline["stages"].([]any); ok {
		var stageMaps []map[string]any
		for _, s := range stages {
			if m, ok := s.(map[string]any); ok {
				stageMaps = append(stageMaps, m)
			}
		}
		if len(stageMaps) > 0 {
			spec["Stages"] = stageMaps
		}
	}

	r, err := store.Create("pipeline", name, spec)
	if err != nil {
		return nil, err
	}

	arn := id.CodePipelineARN(name)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", name)

	if tags, ok := params["tags"].([]any); ok && len(tags) > 0 {
		store.SetTags(r.URN, awsutil.ParseECSTags(tags))
	}

	return map[string]any{
		"pipeline": m.formatPipeline(r, arn, store),
	}, nil
}

func (m *CodePipelineMapper) getPipeline(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["name"].(string)
	r, err := store.GetByName("pipeline", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	return map[string]any{
		"pipeline": m.formatPipeline(r, r.ProviderARN["aws"], store),
		"metadata": map[string]any{
			"pipelineArn": r.ProviderARN["aws"],
			"created":     float64(r.CreatedAt.Unix()),
			"updated":     float64(r.UpdatedAt.Unix()),
		},
	}, nil
}

func (m *CodePipelineMapper) updatePipeline(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	pipeline, _ := params["pipeline"].(map[string]any)
	if pipeline == nil {
		return nil, &core.InvalidParameterError{Field: "pipeline", Message: "pipeline is required"}
	}

	name, _ := pipeline["name"].(string)
	r, err := store.GetByName("pipeline", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	updates := map[string]any{}
	if v, ok := pipeline["artifactStore"].(map[string]any); ok {
		updates["ArtifactStore"] = v
	}
	if stages, ok := pipeline["stages"].([]any); ok {
		var stageMaps []map[string]any
		for _, s := range stages {
			if m, ok := s.(map[string]any); ok {
				stageMaps = append(stageMaps, m)
			}
		}
		if len(stageMaps) > 0 {
			updates["Stages"] = stageMaps
		}
	}

	if len(updates) > 0 {
		store.Update(r.URN, updates)
	}

	return map[string]any{
		"pipeline": m.formatPipeline(r, r.ProviderARN["aws"], store),
	}, nil
}

func (m *CodePipelineMapper) deletePipeline(params map[string]any, store *core.Store) (any, error) {
	name, _ := params["name"].(string)
	r, err := store.GetByName("pipeline", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (m *CodePipelineMapper) listTagsForResource(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["resourceArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return map[string]any{"tags": []any{}}, nil
	}
	tags, _ := store.GetTags(r.URN)
	var tagList []map[string]any
	for k, v := range tags {
		tagList = append(tagList, map[string]any{"key": k, "value": v})
	}
	if tagList == nil {
		tagList = make([]map[string]any, 0)
	}
	return map[string]any{"tags": tagList}, nil
}

func (m *CodePipelineMapper) formatPipeline(r *core.Resource, arn string, store *core.Store) map[string]any {
	result := map[string]any{
		"name": r.Spec["Name"],
	}

	version := 1
	if v, ok := r.Outputs["Version"].(int); ok {
		version = v
	}
	result["version"] = version

	if roleRef, ok := r.Spec["RoleRef"].(string); ok {
		if roleR, err := store.Get(roleRef); err == nil {
			result["roleArn"] = roleR.ProviderARN["aws"]
		}
	}
	if v, ok := r.Spec["ArtifactStore"]; ok {
		result["artifactStore"] = v
	}
	if v, ok := r.Spec["Stages"]; ok {
		result["stages"] = v
	}

	return result
}
