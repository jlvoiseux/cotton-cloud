package resources

import (
	"errors"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestContainerRegistry(t *testing.T) {
	s := newTestStore()
	repo, err := s.Create("container-registry", "my-repo", map[string]any{
		"Name": "my-repo",
	})
	if err != nil {
		t.Fatalf("Create registry: %v", err)
	}
	url, ok := repo.Outputs["RepositoryURL"].(string)
	if !ok || !strings.Contains(url, "my-repo") {
		t.Errorf("RepositoryURL = %v, expected to contain 'my-repo'", url)
	}
}

func TestRole(t *testing.T) {
	s := newTestStore()
	role, err := s.Create("role", "exec-role", map[string]any{
		"Name": "ecs-execution-role",
	})
	if err != nil {
		t.Fatalf("Create role: %v", err)
	}
	uid, ok := role.Outputs["UniqueID"].(string)
	if !ok || !strings.HasPrefix(uid, "AROA") {
		t.Errorf("UniqueID = %v, expected to start with 'AROA'", uid)
	}
	if role.Outputs["CreateDate"] == nil {
		t.Error("CreateDate should be set")
	}
}

func TestPolicy(t *testing.T) {
	s := newTestStore()
	pol, err := s.Create("policy", "my-policy", map[string]any{
		"Name":           "my-policy",
		"PolicyDocument": `{"Version":"2012-10-17","Statement":[]}`,
	})
	if err != nil {
		t.Fatalf("Create policy: %v", err)
	}
	if pol.Outputs["DefaultVersionID"] != "v1" {
		t.Errorf("DefaultVersionID = %v, want v1", pol.Outputs["DefaultVersionID"])
	}
	if pol.Outputs["AttachmentCount"] != 0 {
		t.Errorf("AttachmentCount = %v, want 0", pol.Outputs["AttachmentCount"])
	}
}

func TestPolicyBinding(t *testing.T) {
	s := newTestStore()
	role, _ := s.Create("role", "r1", map[string]any{"Name": "r1"})
	pol, _ := s.Create("policy", "p1", map[string]any{"Name": "p1"})

	_, err := s.Create("policy-binding", "", map[string]any{
		"RoleRef":   role.URN,
		"PolicyRef": pol.URN,
	})
	if err != nil {
		t.Fatalf("Create binding: %v", err)
	}
}

func TestPolicyBindingMissingRole(t *testing.T) {
	s := newTestStore()
	_, err := s.Create("policy-binding", "", map[string]any{
		"RoleRef": "urn:cotton:role/role-nonexist",
	})
	if err == nil {
		t.Fatal("should fail with missing role ref")
	}
	var rnf *core.RefNotFoundError
	if !errors.As(err, &rnf) {
		t.Fatalf("expected RefNotFoundError, got %T: %v", err, err)
	}
}
