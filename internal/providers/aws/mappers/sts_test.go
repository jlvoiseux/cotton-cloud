package mappers

import (
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
)

func newTestStore() *core.Store {
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	return core.NewStore(reg)
}

func testIdentity() *Identity {
	return &Identity{
		AccountID: "123456789012",
		Region:    "us-east-1",
		Partition: "aws",
	}
}

func TestGetCallerIdentity(t *testing.T) {
	m := NewSTSMapper()
	result, err := m.Handle("GetCallerIdentity", nil, newTestStore(), testIdentity())
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	r := result.(*GetCallerIdentityResult)
	if r.Account != "123456789012" {
		t.Errorf("Account = %q", r.Account)
	}
	if r.Arn != "arn:aws:iam::123456789012:root" {
		t.Errorf("Arn = %q", r.Arn)
	}
	if r.UserId != "123456789012" {
		t.Errorf("UserId = %q", r.UserId)
	}
}
