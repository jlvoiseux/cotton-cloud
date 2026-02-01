package mappers

import (
	"testing"
)

func TestIAMRoleLifecycle(t *testing.T) {
	m := NewIAMMapper()
	store := newTestStore()
	id := testIdentity()

	// Create role
	result, err := m.Handle("CreateRole", map[string]any{
		"RoleName":                 "test-role",
		"AssumeRolePolicyDocument": `{"Version":"2012-10-17"}`,
		"Path":                     "/",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateRole error: %v", err)
	}
	role := result.(*GetRoleResult).Role
	if role.RoleName != "test-role" {
		t.Errorf("RoleName = %q", role.RoleName)
	}
	if role.Arn == "" {
		t.Error("Arn is empty")
	}
	if role.RoleId == "" {
		t.Error("RoleId is empty")
	}
	if role.MaxSessionDuration != 3600 {
		t.Errorf("MaxSessionDuration = %d, want 3600", role.MaxSessionDuration)
	}

	// GetRole
	getResult, err := m.Handle("GetRole", map[string]any{"RoleName": "test-role"}, store, id)
	if err != nil {
		t.Fatalf("GetRole error: %v", err)
	}
	if getResult.(*GetRoleResult).Role.RoleName != "test-role" {
		t.Error("GetRole returned wrong role")
	}

	// DeleteRole
	_, err = m.Handle("DeleteRole", map[string]any{"RoleName": "test-role"}, store, id)
	if err != nil {
		t.Fatalf("DeleteRole error: %v", err)
	}
}

func TestIAMPolicyLifecycle(t *testing.T) {
	m := NewIAMMapper()
	store := newTestStore()
	id := testIdentity()

	// Create policy
	result, err := m.Handle("CreatePolicy", map[string]any{
		"PolicyName":     "test-policy",
		"PolicyDocument": `{"Version":"2012-10-17","Statement":[]}`,
	}, store, id)
	if err != nil {
		t.Fatalf("CreatePolicy error: %v", err)
	}
	pol := result.(*GetPolicyResult).Policy
	if pol.PolicyName != "test-policy" {
		t.Errorf("PolicyName = %q", pol.PolicyName)
	}
	if pol.DefaultVersionId != "v1" {
		t.Errorf("DefaultVersionId = %q", pol.DefaultVersionId)
	}

	// GetPolicyVersion
	vResult, err := m.Handle("GetPolicyVersion", map[string]any{
		"PolicyArn": pol.Arn,
		"VersionId": "v1",
	}, store, id)
	if err != nil {
		t.Fatalf("GetPolicyVersion error: %v", err)
	}
	v := vResult.(*GetPolicyVersionResult)
	if v.PolicyVersion.Document == "" {
		t.Error("PolicyVersion.Document is empty")
	}

	// DeletePolicy
	_, err = m.Handle("DeletePolicy", map[string]any{"PolicyArn": pol.Arn}, store, id)
	if err != nil {
		t.Fatalf("DeletePolicy error: %v", err)
	}
}

func TestIAMAttachManagedPolicy(t *testing.T) {
	m := NewIAMMapper()
	store := newTestStore()
	id := testIdentity()

	// Create role
	m.Handle("CreateRole", map[string]any{
		"RoleName": "my-role",
		"Path":     "/",
	}, store, id)

	// Create custom policy
	polResult, _ := m.Handle("CreatePolicy", map[string]any{
		"PolicyName":     "custom-policy",
		"PolicyDocument": "{}",
	}, store, id)
	customARN := polResult.(*GetPolicyResult).Policy.Arn

	// Attach managed policy (no resource exists)
	managedARN := "arn:aws:iam::aws:policy/AmazonECSTaskExecutionRolePolicy"
	_, err := m.Handle("AttachRolePolicy", map[string]any{
		"RoleName":  "my-role",
		"PolicyArn": managedARN,
	}, store, id)
	if err != nil {
		t.Fatalf("Attach managed policy error: %v", err)
	}

	// Attach custom policy
	_, err = m.Handle("AttachRolePolicy", map[string]any{
		"RoleName":  "my-role",
		"PolicyArn": customARN,
	}, store, id)
	if err != nil {
		t.Fatalf("Attach custom policy error: %v", err)
	}

	// ListAttachedRolePolicies
	listResult, err := m.Handle("ListAttachedRolePolicies", map[string]any{
		"RoleName": "my-role",
	}, store, id)
	if err != nil {
		t.Fatalf("ListAttachedRolePolicies error: %v", err)
	}
	attached := listResult.(*ListAttachedRolePoliciesResult)
	if len(attached.AttachedPolicies.Members) != 2 {
		t.Fatalf("expected 2 attached policies, got %d", len(attached.AttachedPolicies.Members))
	}
}
