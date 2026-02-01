package mappers

import (
	"testing"
)

func TestCodeDeployBlueGreenConfig(t *testing.T) {
	m := NewCodeDeployMapper()
	store := newTestStore()
	id := testIdentity()

	// Create application
	_, err := m.Handle("CreateApplication", map[string]any{
		"applicationName": "my-app",
		"computePlatform": "ECS",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateApplication error: %v", err)
	}

	// Get application
	getResult, err := m.Handle("GetApplication", map[string]any{
		"applicationName": "my-app",
	}, store, id)
	if err != nil {
		t.Fatalf("GetApplication error: %v", err)
	}
	app := getResult.(map[string]any)["application"].(map[string]any)
	if app["applicationName"] != "my-app" {
		t.Errorf("applicationName = %q", app["applicationName"])
	}
	if app["computePlatform"] != "ECS" {
		t.Errorf("computePlatform = %q", app["computePlatform"])
	}

	// Create deployment group with complex config
	blueGreenConfig := map[string]any{
		"deploymentReadyOption": map[string]any{
			"actionOnTimeout": "CONTINUE_DEPLOYMENT",
		},
		"terminateBlueInstancesOnDeploymentSuccess": map[string]any{
			"action":                          "TERMINATE",
			"terminationWaitTimeInMinutes": float64(5),
		},
	}

	dgResult, err := m.Handle("CreateDeploymentGroup", map[string]any{
		"applicationName":     "my-app",
		"deploymentGroupName": "my-dg",
		"deploymentConfigName": "CodeDeployDefault.ECSAllAtOnce",
		"deploymentStyle": map[string]any{
			"deploymentType":   "BLUE_GREEN",
			"deploymentOption": "WITH_TRAFFIC_CONTROL",
		},
		"blueGreenDeploymentConfiguration": blueGreenConfig,
		"autoRollbackConfiguration": map[string]any{
			"enabled": true,
			"events":  []any{"DEPLOYMENT_FAILURE"},
		},
	}, store, id)
	if err != nil {
		t.Fatalf("CreateDeploymentGroup error: %v", err)
	}
	if dgResult.(map[string]any)["deploymentGroupId"] == "" {
		t.Error("deploymentGroupId is empty")
	}

	// Get deployment group - verify round-trip
	getDGResult, err := m.Handle("GetDeploymentGroup", map[string]any{
		"applicationName":     "my-app",
		"deploymentGroupName": "my-dg",
	}, store, id)
	if err != nil {
		t.Fatalf("GetDeploymentGroup error: %v", err)
	}
	dgInfo := getDGResult.(map[string]any)["deploymentGroupInfo"].(map[string]any)
	if dgInfo["deploymentGroupName"] != "my-dg" {
		t.Errorf("deploymentGroupName = %q", dgInfo["deploymentGroupName"])
	}
	if dgInfo["deploymentConfigName"] != "CodeDeployDefault.ECSAllAtOnce" {
		t.Errorf("deploymentConfigName = %q", dgInfo["deploymentConfigName"])
	}
	bgConfig := dgInfo["blueGreenDeploymentConfiguration"].(map[string]any)
	if bgConfig == nil {
		t.Error("blueGreenConfig is nil")
	}

	// Delete deployment group
	_, err = m.Handle("DeleteDeploymentGroup", map[string]any{
		"applicationName":     "my-app",
		"deploymentGroupName": "my-dg",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteDeploymentGroup error: %v", err)
	}

	// Delete application
	_, err = m.Handle("DeleteApplication", map[string]any{
		"applicationName": "my-app",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteApplication error: %v", err)
	}
}
