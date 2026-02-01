package mappers

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestECRRepositoryLifecycle(t *testing.T) {
	m := NewECRMapper()
	store := newTestStore()
	id := testIdentity()

	// Create repository
	result, err := m.Handle("CreateRepository", map[string]any{
		"repositoryName": "my-app",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateRepository error: %v", err)
	}
	repo := result.(map[string]any)["repository"].(map[string]any)
	if repo["repositoryName"] != "my-app" {
		t.Errorf("repositoryName = %q", repo["repositoryName"])
	}

	repoURI := repo["repositoryUri"].(string)
	if repoURI != "123456789012.dkr.ecr.us-east-1.amazonaws.com/my-app" {
		t.Errorf("repositoryUri = %q", repoURI)
	}

	arn := repo["repositoryArn"].(string)
	if !strings.Contains(arn, "repository/my-app") {
		t.Errorf("ARN format wrong: %q", arn)
	}

	// Describe by name
	descResult, err := m.Handle("DescribeRepositories", map[string]any{
		"repositoryNames": []any{"my-app"},
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeRepositories error: %v", err)
	}
	repos := descResult.(map[string]any)["repositories"].([]map[string]any)
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}
	if repos[0]["repositoryName"] != "my-app" {
		t.Error("wrong repo returned")
	}

	// Delete
	_, err = m.Handle("DeleteRepository", map[string]any{
		"repositoryName": "my-app",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteRepository error: %v", err)
	}
}

func TestECRGetAuthorizationToken(t *testing.T) {
	m := NewECRMapper()
	store := newTestStore()
	id := testIdentity()

	result, err := m.Handle("GetAuthorizationToken", map[string]any{}, store, id)
	if err != nil {
		t.Fatalf("GetAuthorizationToken error: %v", err)
	}
	authData := result.(map[string]any)["authorizationData"].([]any)
	if len(authData) != 1 {
		t.Fatalf("expected 1 auth data, got %d", len(authData))
	}
	entry := authData[0].(map[string]any)

	token := entry["authorizationToken"].(string)
	decoded, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("base64 decode error: %v", err)
	}
	if !strings.HasPrefix(string(decoded), "AWS:") {
		t.Errorf("decoded token = %q, expected AWS: prefix", decoded)
	}

	proxyEndpoint := entry["proxyEndpoint"].(string)
	if !strings.Contains(proxyEndpoint, "123456789012.dkr.ecr.us-east-1.amazonaws.com") {
		t.Errorf("proxyEndpoint = %q", proxyEndpoint)
	}
}

func TestECRTagging(t *testing.T) {
	m := NewECRMapper()
	store := newTestStore()
	id := testIdentity()

	// Create repo
	result, _ := m.Handle("CreateRepository", map[string]any{
		"repositoryName": "tag-test",
	}, store, id)
	arn := result.(map[string]any)["repository"].(map[string]any)["repositoryArn"].(string)

	// Tag
	_, err := m.Handle("TagResource", map[string]any{
		"resourceArn": arn,
		"tags":        []any{map[string]any{"key": "env", "value": "prod"}},
	}, store, id)
	if err != nil {
		t.Fatalf("TagResource error: %v", err)
	}

	// List tags
	tagResult, err := m.Handle("ListTagsForResource", map[string]any{
		"resourceArn": arn,
	}, store, id)
	if err != nil {
		t.Fatalf("ListTagsForResource error: %v", err)
	}
	tags := tagResult.(map[string]any)["tags"].([]map[string]string)
	if len(tags) != 1 {
		t.Fatalf("expected 1 tag, got %d", len(tags))
	}
	if tags[0]["key"] != "env" || tags[0]["value"] != "prod" {
		t.Errorf("tag = %v", tags[0])
	}
}
