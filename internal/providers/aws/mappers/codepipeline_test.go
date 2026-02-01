package mappers

import (
	"testing"
)

func TestCodePipelineMultiStage(t *testing.T) {
	m := NewCodePipelineMapper()
	store := newTestStore()
	id := testIdentity()

	stages := []any{
		map[string]any{
			"name": "Source",
			"actions": []any{
				map[string]any{
					"name": "SourceAction",
					"actionTypeId": map[string]any{
						"category": "Source",
						"owner":    "AWS",
						"provider": "CodeCommit",
						"version":  "1",
					},
				},
			},
		},
		map[string]any{
			"name": "Deploy",
			"actions": []any{
				map[string]any{
					"name": "DeployAction",
					"actionTypeId": map[string]any{
						"category": "Deploy",
						"owner":    "AWS",
						"provider": "ECS",
						"version":  "1",
					},
				},
			},
		},
	}

	// Create pipeline
	result, err := m.Handle("CreatePipeline", map[string]any{
		"pipeline": map[string]any{
			"name": "my-pipeline",
			"artifactStore": map[string]any{
				"type":     "S3",
				"location": "my-bucket",
			},
			"stages": stages,
		},
	}, store, id)
	if err != nil {
		t.Fatalf("CreatePipeline error: %v", err)
	}
	pipe := result.(map[string]any)["pipeline"].(map[string]any)
	if pipe["name"] != "my-pipeline" {
		t.Errorf("name = %q", pipe["name"])
	}
	if pipe["version"] != 1 {
		t.Errorf("version = %v", pipe["version"])
	}

	// Get pipeline
	getResult, err := m.Handle("GetPipeline", map[string]any{
		"name": "my-pipeline",
	}, store, id)
	if err != nil {
		t.Fatalf("GetPipeline error: %v", err)
	}
	getPipe := getResult.(map[string]any)["pipeline"].(map[string]any)
	pipeStages := getPipe["stages"].([]map[string]any)
	if len(pipeStages) != 2 {
		t.Errorf("expected 2 stages, got %d", len(pipeStages))
	}

	// Delete pipeline
	_, err = m.Handle("DeletePipeline", map[string]any{
		"name": "my-pipeline",
	}, store, id)
	if err != nil {
		t.Fatalf("DeletePipeline error: %v", err)
	}
}
