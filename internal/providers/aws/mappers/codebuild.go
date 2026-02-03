package mappers

import (
	"fmt"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type CodeBuildMapper struct{}

func NewCodeBuildMapper() *CodeBuildMapper {
	return &CodeBuildMapper{}
}

func (m *CodeBuildMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreateProject":
		return m.createProject(params, store, id)
	case "BatchGetProjects":
		return m.batchGetProjects(params, store, id)
	case "UpdateProject":
		return m.updateProject(params, store, id)
	case "DeleteProject":
		return m.deleteProject(params, store)
	default:
		return nil, fmt.Errorf("CodeBuild action not implemented: %s", action)
	}
}

func (m *CodeBuildMapper) createProject(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["name"].(string)
	if name == "" {
		return nil, &core.InvalidParameterError{Field: "name", Message: "name is required"}
	}

	spec := map[string]any{"Name": name}

	if v, ok := params["serviceRole"].(string); ok {
		roleR, err := store.GetByProviderARN("aws", v)
		if err == nil {
			spec["ServiceRoleRef"] = roleR.URN
		}
	}
	if v, ok := params["source"].(map[string]any); ok {
		spec["Source"] = v
	}
	if v, ok := params["artifacts"].(map[string]any); ok {
		spec["Artifacts"] = v
	}
	if v, ok := params["environment"].(map[string]any); ok {
		spec["Environment"] = v
		if envVars, ok := v["environmentVariables"].([]any); ok {
			flat := map[string]any{}
			for _, ev := range envVars {
				if m, ok := ev.(map[string]any); ok {
					if name, _ := m["name"].(string); name != "" {
						flat[name] = m["value"]
					}
				}
			}
			spec["EnvironmentVariables"] = flat
			if folderPath, ok := flat["FOLDER_PATH"].(string); ok {
				if src, ok := spec["Source"].(map[string]any); ok {
					if _, exists := src["FolderPath"]; !exists {
						src["FolderPath"] = folderPath
					}
				}
			}
		}
	}
	if v, ok := params["timeoutInMinutes"].(float64); ok {
		spec["BuildTimeout"] = int(v)
	}
	if v, ok := params["queuedTimeoutInMinutes"].(float64); ok {
		spec["QueuedTimeout"] = int(v)
	}
	if v, ok := params["logsConfig"].(map[string]any); ok {
		spec["LogsConfig"] = v
	}
	if v, ok := params["description"].(string); ok {
		spec["Description"] = v
	}

	r, err := store.Create("build-project", name, spec)
	if err != nil {
		return nil, err
	}

	arn := id.CodeBuildARN(name)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", name)

	return map[string]any{
		"project": m.formatProject(r, arn, store),
	}, nil
}

func (m *CodeBuildMapper) batchGetProjects(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	names, _ := params["names"].([]any)
	projects := make([]map[string]any, 0)
	notFound := make([]string, 0)

	for _, n := range names {
		name, _ := n.(string)
		// Try by name first, then by ARN
		r, err := store.GetByName("build-project", name)
		if err != nil {
			r, err = store.GetByProviderARN("aws", name)
		}
		if err != nil {
			notFound = append(notFound, name)
			continue
		}
		projects = append(projects, m.formatProject(r, r.ProviderARN["aws"], store))
	}

	return map[string]any{
		"projects":         projects,
		"projectsNotFound": notFound,
	}, nil
}

func (m *CodeBuildMapper) updateProject(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["name"].(string)
	r, err := store.GetByName("build-project", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	updates := map[string]any{}
	if v, ok := params["source"].(map[string]any); ok {
		updates["Source"] = v
	}
	if v, ok := params["artifacts"].(map[string]any); ok {
		updates["Artifacts"] = v
	}
	if v, ok := params["environment"].(map[string]any); ok {
		updates["Environment"] = v
		if envVars, ok := v["environmentVariables"].([]any); ok {
			flat := map[string]any{}
			for _, ev := range envVars {
				if m, ok := ev.(map[string]any); ok {
					if name, _ := m["name"].(string); name != "" {
						flat[name] = m["value"]
					}
				}
			}
			updates["EnvironmentVariables"] = flat
			if folderPath, ok := flat["FOLDER_PATH"].(string); ok {
				src := updates["Source"]
				if src == nil {
					src = r.Spec["Source"]
				}
				if srcMap, ok := src.(map[string]any); ok {
					if _, exists := srcMap["FolderPath"]; !exists {
						srcMap["FolderPath"] = folderPath
						updates["Source"] = srcMap
					}
				}
			}
		}
	}
	if v, ok := params["logsConfig"].(map[string]any); ok {
		updates["LogsConfig"] = v
	}
	if v, ok := params["description"].(string); ok {
		updates["Description"] = v
	}
	if v, ok := params["queuedTimeoutInMinutes"].(float64); ok {
		updates["QueuedTimeout"] = int(v)
	}

	if len(updates) > 0 {
		store.Update(r.URN, updates)
	}

	return map[string]any{
		"project": m.formatProject(r, r.ProviderARN["aws"], store),
	}, nil
}

func (m *CodeBuildMapper) deleteProject(params map[string]any, store *core.Store) (any, error) {
	name, _ := params["name"].(string)
	r, err := store.GetByName("build-project", name)
	if err != nil {
		// Try by ARN
		r, err = store.GetByProviderARN("aws", name)
	}
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (m *CodeBuildMapper) formatProject(r *core.Resource, arn string, store *core.Store) map[string]any {
	result := map[string]any{
		"name":              r.Spec["Name"],
		"arn":               arn,
		"created":           r.CreatedAt.UTC().Format(time.RFC3339),
		"projectVisibility": "PRIVATE",
	}

	if v, ok := r.Spec["Description"].(string); ok && v != "" {
		result["description"] = v
	}

	queuedTimeout := 480
	if v, ok := r.Spec["QueuedTimeout"].(int); ok && v > 0 {
		queuedTimeout = v
	}
	result["queuedTimeoutInMinutes"] = queuedTimeout

	if v, ok := r.Spec["Source"]; ok {
		result["source"] = v
	}
	if v, ok := r.Spec["Artifacts"]; ok {
		result["artifacts"] = v
	}
	if v, ok := r.Spec["Environment"]; ok {
		result["environment"] = v
	}
	if v, ok := r.Spec["BuildTimeout"].(int); ok {
		result["timeoutInMinutes"] = v
	}
	if v, ok := r.Spec["LogsConfig"]; ok {
		result["logsConfig"] = v
	}
	if v, ok := r.Spec["ServiceRoleRef"].(string); ok {
		if roleR, err := store.Get(v); err == nil {
			result["serviceRole"] = roleR.ProviderARN["aws"]
		}
	}
	return result
}
