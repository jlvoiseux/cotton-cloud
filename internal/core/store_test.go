package core

import (
	"errors"
	"sync"
	"testing"
)

func newTestStore() *Store {
	reg := NewSchemaRegistry()
	reg.Register(&ResourceSchema{
		Type:     "parent",
		IDPrefix: "par",
		SpecFields: []FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "Value", Type: "int", Required: false, Default: 10},
		},
		StatusDefaults: map[string]any{"State": "active"},
		ComputeOutputs: func(r *Resource, s ResourceStore) {
			r.Outputs["Computed"] = r.Spec["Name"].(string) + "-out"
		},
	})
	reg.Register(&ResourceSchema{
		Type:     "child",
		IDPrefix: "ch",
		SpecFields: []FieldDef{
			{Name: "ParentRef", Type: "ref", Required: true, RefType: "parent"},
			{Name: "Label", Type: "string", Required: false},
		},
		StatusDefaults: map[string]any{"State": "pending"},
	})
	return NewStore(reg)
}

func TestStoreCreateAndGet(t *testing.T) {
	s := newTestStore()

	r, err := s.Create("parent", "my-parent", map[string]any{"Name": "test"})
	if err != nil {
		t.Fatalf("Create() error: %v", err)
	}
	if r.URN == "" {
		t.Fatal("URN should not be empty")
	}
	if r.Type != "parent" {
		t.Errorf("Type = %q, want %q", r.Type, "parent")
	}
	if r.Status["State"] != "active" {
		t.Errorf("Status.State = %v, want %q", r.Status["State"], "active")
	}
	if r.Outputs["Computed"] != "test-out" {
		t.Errorf("Outputs.Computed = %v, want %q", r.Outputs["Computed"], "test-out")
	}
	// Default applied
	if r.Spec["Value"] != 10 {
		t.Errorf("Spec.Value = %v, want 10", r.Spec["Value"])
	}

	got, err := s.Get(r.URN)
	if err != nil {
		t.Fatalf("Get() error: %v", err)
	}
	if got.URN != r.URN {
		t.Errorf("Get URN = %q, want %q", got.URN, r.URN)
	}
}

func TestStoreGetNotFound(t *testing.T) {
	s := newTestStore()
	_, err := s.Get("urn:cotton:parent/par-nonexist")
	if err == nil {
		t.Fatal("Get() should fail for nonexistent URN")
	}
	var nfe *NotFoundError
	if !errors.As(err, &nfe) {
		t.Fatalf("expected NotFoundError, got %T", err)
	}
}

func TestStoreCreateDanglingRef(t *testing.T) {
	s := newTestStore()
	_, err := s.Create("child", "", map[string]any{
		"ParentRef": "urn:cotton:parent/par-nonexist",
	})
	if err == nil {
		t.Fatal("Create() should fail with dangling ref")
	}
	var rnf *RefNotFoundError
	if !errors.As(err, &rnf) {
		t.Fatalf("expected RefNotFoundError, got %T: %v", err, err)
	}
}

func TestStoreCreateWithValidRef(t *testing.T) {
	s := newTestStore()
	parent, err := s.Create("parent", "p1", map[string]any{"Name": "p1"})
	if err != nil {
		t.Fatalf("Create parent error: %v", err)
	}
	child, err := s.Create("child", "", map[string]any{
		"ParentRef": parent.URN,
	})
	if err != nil {
		t.Fatalf("Create child error: %v", err)
	}
	if child.Status["State"] != "pending" {
		t.Errorf("child Status.State = %v, want %q", child.Status["State"], "pending")
	}
}

func TestStoreDeleteWithDependent(t *testing.T) {
	s := newTestStore()
	parent, _ := s.Create("parent", "p1", map[string]any{"Name": "p1"})
	s.Create("child", "", map[string]any{"ParentRef": parent.URN})

	err := s.Delete(parent.URN)
	if err == nil {
		t.Fatal("Delete() should fail when resource has dependents")
	}
	var de *DependencyError
	if !errors.As(err, &de) {
		t.Fatalf("expected DependencyError, got %T: %v", err, err)
	}
}

func TestStoreDeleteSuccess(t *testing.T) {
	s := newTestStore()
	parent, _ := s.Create("parent", "p1", map[string]any{"Name": "p1"})
	child, _ := s.Create("child", "", map[string]any{"ParentRef": parent.URN})

	// Delete child first
	if err := s.Delete(child.URN); err != nil {
		t.Fatalf("Delete child error: %v", err)
	}
	// Now delete parent
	if err := s.Delete(parent.URN); err != nil {
		t.Fatalf("Delete parent error: %v", err)
	}
	if s.Count() != 0 {
		t.Errorf("Count = %d, want 0", s.Count())
	}
}

func TestStoreUpdate(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "p1", map[string]any{"Name": "before"})

	updated, err := s.Update(r.URN, map[string]any{"Name": "after"})
	if err != nil {
		t.Fatalf("Update() error: %v", err)
	}
	if updated.Spec["Name"] != "after" {
		t.Errorf("Spec.Name = %v, want %q", updated.Spec["Name"], "after")
	}
	// ComputeOutputs should have rerun
	if updated.Outputs["Computed"] != "after-out" {
		t.Errorf("Outputs.Computed = %v, want %q", updated.Outputs["Computed"], "after-out")
	}
}

func TestStoreList(t *testing.T) {
	s := newTestStore()
	s.Create("parent", "a", map[string]any{"Name": "a"})
	s.Create("parent", "b", map[string]any{"Name": "b"})

	list := s.List("parent")
	if len(list) != 2 {
		t.Errorf("List len = %d, want 2", len(list))
	}

	list2 := s.List("child")
	if len(list2) != 0 {
		t.Errorf("List child len = %d, want 0", len(list2))
	}
}

func TestStoreGetByName(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "named-one", map[string]any{"Name": "n"})

	got, err := s.GetByName("parent", "named-one")
	if err != nil {
		t.Fatalf("GetByName() error: %v", err)
	}
	if got.URN != r.URN {
		t.Errorf("URN = %q, want %q", got.URN, r.URN)
	}
}

func TestStoreProviderIDIndex(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "p1", map[string]any{"Name": "p1"})

	s.SetProviderID(r.URN, "aws", "vpc-0abc123")
	got, err := s.GetByProviderID("aws", "vpc-0abc123")
	if err != nil {
		t.Fatalf("GetByProviderID() error: %v", err)
	}
	if got.URN != r.URN {
		t.Errorf("URN = %q, want %q", got.URN, r.URN)
	}
}

func TestStoreProviderARNIndex(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "p1", map[string]any{"Name": "p1"})

	s.SetProviderARN(r.URN, "aws", "arn:aws:ec2:us-east-1:123:vpc/vpc-abc")
	got, err := s.GetByProviderARN("aws", "arn:aws:ec2:us-east-1:123:vpc/vpc-abc")
	if err != nil {
		t.Fatalf("GetByProviderARN() error: %v", err)
	}
	if got.URN != r.URN {
		t.Errorf("URN = %q, want %q", got.URN, r.URN)
	}
}

func TestStoreCounter(t *testing.T) {
	s := newTestStore()
	if s.GetCounter("test") != 0 {
		t.Errorf("initial counter should be 0")
	}
	v1 := s.IncrementCounter("test")
	if v1 != 1 {
		t.Errorf("first increment = %d, want 1", v1)
	}
	v2 := s.IncrementCounter("test")
	if v2 != 2 {
		t.Errorf("second increment = %d, want 2", v2)
	}
	if s.GetCounter("test") != 2 {
		t.Errorf("GetCounter = %d, want 2", s.GetCounter("test"))
	}
}

func TestStoreConcurrentReads(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "p1", map[string]any{"Name": "p1"})

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Get(r.URN)
			if err != nil {
				t.Errorf("concurrent Get() error: %v", err)
			}
			s.List("parent")
		}()
	}
	wg.Wait()
}

func TestStoreConcurrentCreates(t *testing.T) {
	s := newTestStore()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := s.Create("parent", "", map[string]any{"Name": "test"})
			if err != nil {
				t.Errorf("concurrent Create() error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if s.Count() != 100 {
		t.Errorf("Count = %d, want 100", s.Count())
	}
}

func TestStoreDeleteRemovesFromAllIndexes(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "named", map[string]any{"Name": "n"})
	s.SetProviderID(r.URN, "aws", "vpc-test")
	s.SetProviderARN(r.URN, "aws", "arn:aws:test")

	if err := s.Delete(r.URN); err != nil {
		t.Fatalf("Delete() error: %v", err)
	}

	if _, err := s.Get(r.URN); err == nil {
		t.Error("Get should fail after delete")
	}
	if _, err := s.GetByName("parent", "named"); err == nil {
		t.Error("GetByName should fail after delete")
	}
	if _, err := s.GetByProviderID("aws", "vpc-test"); err == nil {
		t.Error("GetByProviderID should fail after delete")
	}
	if _, err := s.GetByProviderARN("aws", "arn:aws:test"); err == nil {
		t.Error("GetByProviderARN should fail after delete")
	}
	if len(s.List("parent")) != 0 {
		t.Error("List should return empty after delete")
	}
}
