package mappers

import (
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type CodeDeployMapper struct{}

func NewCodeDeployMapper() *CodeDeployMapper {
	return &CodeDeployMapper{}
}

func (m *CodeDeployMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreateApplication":
		return m.createApplication(params, store, id)
	case "GetApplication":
		return m.getApplication(params, store)
	case "DeleteApplication":
		return m.deleteApplication(params, store)
	case "CreateDeploymentGroup":
		return m.createDeploymentGroup(params, store, id)
	case "GetDeploymentGroup":
		return m.getDeploymentGroup(params, store, id)
	case "UpdateDeploymentGroup":
		return m.updateDeploymentGroup(params, store, id)
	case "DeleteDeploymentGroup":
		return m.deleteDeploymentGroup(params, store)
	case "ListTagsForResource":
		return m.listTagsForResource()
	default:
		return nil, fmt.Errorf("CodeDeploy action not implemented: %s", action)
	}
}

func (m *CodeDeployMapper) createApplication(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["applicationName"].(string)
	if name == "" {
		return nil, &core.InvalidParameterError{Field: "applicationName", Message: "applicationName is required"}
	}

	spec := map[string]any{"Name": name}
	if cp, ok := params["computePlatform"].(string); ok {
		spec["ComputePlatform"] = cp
	}

	r, err := store.Create("deploy-application", name, spec)
	if err != nil {
		return nil, err
	}

	arn := id.CodeDeployARN("application:" + name)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", name)

	appID := ""
	if v, ok := r.Outputs["ApplicationID"].(string); ok {
		appID = v
	}

	return map[string]any{
		"applicationId": appID,
	}, nil
}

func (m *CodeDeployMapper) getApplication(params map[string]any, store *core.Store) (any, error) {
	name, _ := params["applicationName"].(string)
	r, err := store.GetByName("deploy-application", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	appID := ""
	if v, ok := r.Outputs["ApplicationID"].(string); ok {
		appID = v
	}
	cp := "ECS"
	if v, ok := r.Spec["ComputePlatform"].(string); ok {
		cp = v
	}

	return map[string]any{
		"application": map[string]any{
			"applicationId":   appID,
			"applicationName": name,
			"computePlatform": cp,
		},
	}, nil
}

func (m *CodeDeployMapper) deleteApplication(params map[string]any, store *core.Store) (any, error) {
	name, _ := params["applicationName"].(string)
	r, err := store.GetByName("deploy-application", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (m *CodeDeployMapper) createDeploymentGroup(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	appName, _ := params["applicationName"].(string)
	dgName, _ := params["deploymentGroupName"].(string)
	if dgName == "" {
		return nil, &core.InvalidParameterError{Field: "deploymentGroupName", Message: "deploymentGroupName is required"}
	}

	appR, err := store.GetByName("deploy-application", appName)
	if err != nil {
		return nil, &core.NotFoundError{URN: appName}
	}

	spec := map[string]any{
		"Name":           dgName,
		"ApplicationRef": appR.URN,
	}

	// Resolve service role
	if roleArn, ok := params["serviceRoleArn"].(string); ok {
		roleR, err := store.GetByProviderARN("aws", roleArn)
		if err == nil {
			spec["ServiceRoleRef"] = roleR.URN
		}
	}

	// Store complex configs directly
	if v, ok := params["deploymentStyle"].(map[string]any); ok {
		spec["DeploymentStyle"] = v
	}
	if v, ok := params["blueGreenDeploymentConfiguration"].(map[string]any); ok {
		spec["BlueGreenConfig"] = v
	}
	if v, ok := params["autoRollbackConfiguration"].(map[string]any); ok {
		spec["AutoRollbackConfig"] = v
	}
	if v, ok := params["loadBalancerInfo"].(map[string]any); ok {
		spec["LoadBalancerInfo"] = v
	}
	if v, ok := params["deploymentConfigName"].(string); ok {
		spec["DeploymentConfigName"] = v
	}

	// ECS services
	if ecsServices, ok := params["ecsServices"].([]any); ok {
		var svcMaps []map[string]any
		for _, s := range ecsServices {
			if m, ok := s.(map[string]any); ok {
				svcMaps = append(svcMaps, m)
			}
		}
		if len(svcMaps) > 0 {
			spec["ECSServices"] = svcMaps
		}
	}

	// Trigger configs
	if tcs, ok := params["triggerConfigurations"].([]any); ok {
		var tcMaps []map[string]any
		for _, tc := range tcs {
			if m, ok := tc.(map[string]any); ok {
				tcMaps = append(tcMaps, m)
			}
		}
		if len(tcMaps) > 0 {
			spec["TriggerConfigs"] = tcMaps
		}
	}

	r, err := store.Create("deploy-group", dgName, spec)
	if err != nil {
		return nil, err
	}

	store.SetProviderID(r.URN, "aws", dgName)

	return map[string]any{
		"deploymentGroupId": r.ID,
	}, nil
}

func (m *CodeDeployMapper) getDeploymentGroup(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	dgName, _ := params["deploymentGroupName"].(string)
	r, err := store.GetByName("deploy-group", dgName)
	if err != nil {
		return nil, &core.NotFoundError{URN: dgName}
	}

	return map[string]any{
		"deploymentGroupInfo": m.formatDeployGroup(r, store),
	}, nil
}

func (m *CodeDeployMapper) updateDeploymentGroup(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	dgName, _ := params["currentDeploymentGroupName"].(string)
	if dgName == "" {
		dgName, _ = params["deploymentGroupName"].(string)
	}
	r, err := store.GetByName("deploy-group", dgName)
	if err != nil {
		return nil, &core.NotFoundError{URN: dgName}
	}

	updates := map[string]any{}
	if v, ok := params["deploymentStyle"].(map[string]any); ok {
		updates["DeploymentStyle"] = v
	}
	if v, ok := params["blueGreenDeploymentConfiguration"].(map[string]any); ok {
		updates["BlueGreenConfig"] = v
	}
	if v, ok := params["autoRollbackConfiguration"].(map[string]any); ok {
		updates["AutoRollbackConfig"] = v
	}
	if v, ok := params["loadBalancerInfo"].(map[string]any); ok {
		updates["LoadBalancerInfo"] = v
	}

	if len(updates) > 0 {
		store.Update(r.URN, updates)
	}

	return map[string]any{}, nil
}

func (m *CodeDeployMapper) deleteDeploymentGroup(params map[string]any, store *core.Store) (any, error) {
	dgName, _ := params["deploymentGroupName"].(string)
	r, err := store.GetByName("deploy-group", dgName)
	if err != nil {
		return nil, &core.NotFoundError{URN: dgName}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (m *CodeDeployMapper) formatDeployGroup(r *core.Resource, store *core.Store) map[string]any {
	result := map[string]any{
		"deploymentGroupId":   r.ID,
		"deploymentGroupName": r.Spec["Name"],
	}

	if appRef, ok := r.Spec["ApplicationRef"].(string); ok {
		if appR, err := store.Get(appRef); err == nil {
			result["applicationName"] = appR.Spec["Name"]
		}
	}
	if roleRef, ok := r.Spec["ServiceRoleRef"].(string); ok {
		if roleR, err := store.Get(roleRef); err == nil {
			result["serviceRoleArn"] = roleR.ProviderARN["aws"]
		}
	}
	if v, ok := r.Spec["DeploymentStyle"]; ok {
		result["deploymentStyle"] = v
	}
	if v, ok := r.Spec["BlueGreenConfig"]; ok {
		result["blueGreenDeploymentConfiguration"] = v
	}
	if v, ok := r.Spec["AutoRollbackConfig"]; ok {
		result["autoRollbackConfiguration"] = v
	}
	if v, ok := r.Spec["LoadBalancerInfo"]; ok {
		result["loadBalancerInfo"] = v
	}
	if v, ok := r.Spec["DeploymentConfigName"]; ok {
		result["deploymentConfigName"] = v
	}
	if v, ok := r.Spec["ECSServices"]; ok {
		result["ecsServices"] = v
	}
	if v, ok := r.Spec["TriggerConfigs"]; ok {
		result["triggerConfigurations"] = v
	}

	return result
}

func (m *CodeDeployMapper) listTagsForResource() (any, error) {
	return map[string]any{
		"Tags": []any{},
	}, nil
}
