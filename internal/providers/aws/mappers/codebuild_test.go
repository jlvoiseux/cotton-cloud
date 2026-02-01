package mappers

import (
	"testing"
)

func TestCodeBuildProjectCRUD(t *testing.T) {
	m := NewCodeBuildMapper()
	store := newTestStore()
	id := testIdentity()

	// Create project
	result, err := m.Handle("CreateProject", map[string]any{
		"name": "my-build",
		"source": map[string]any{
			"type":     "CODECOMMIT",
			"location": "https://git-codecommit.us-east-1.amazonaws.com/v1/repos/my-repo",
		},
		"artifacts": map[string]any{
			"type": "NO_ARTIFACTS",
		},
		"environment": map[string]any{
			"type":           "LINUX_CONTAINER",
			"computeType":    "BUILD_GENERAL1_SMALL",
			"image":          "aws/codebuild/standard:5.0",
			"privilegedMode": true,
		},
	}, store, id)
	if err != nil {
		t.Fatalf("CreateProject error: %v", err)
	}
	proj := result.(map[string]any)["project"].(map[string]any)
	if proj["name"] != "my-build" {
		t.Errorf("name = %q", proj["name"])
	}
	if proj["arn"] == nil {
		t.Error("missing arn")
	}

	// BatchGetProjects
	batchResult, err := m.Handle("BatchGetProjects", map[string]any{
		"names": []any{"my-build"},
	}, store, id)
	if err != nil {
		t.Fatalf("BatchGetProjects error: %v", err)
	}
	projects := batchResult.(map[string]any)["projects"].([]map[string]any)
	if len(projects) != 1 {
		t.Fatalf("expected 1 project, got %d", len(projects))
	}

	// Update
	_, err = m.Handle("UpdateProject", map[string]any{
		"name": "my-build",
		"source": map[string]any{
			"type":     "GITHUB",
			"location": "https://github.com/user/repo",
		},
	}, store, id)
	if err != nil {
		t.Fatalf("UpdateProject error: %v", err)
	}

	// Delete
	_, err = m.Handle("DeleteProject", map[string]any{
		"name": "my-build",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteProject error: %v", err)
	}
}
