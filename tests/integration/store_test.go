package integration

import (
	"errors"
	"sync"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func newIntegrationStore() *core.Store {
	reg := core.NewSchemaRegistry()
	reg.Register(&core.ResourceSchema{
		Type:     "parent",
		IDPrefix: "par",
		SpecFields: []core.FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "Value", Type: "int", Required: false, Default: 10},
		},
		StatusDefaults: map[string]any{"State": "active"},
		ComputeOutputs: func(r *core.Resource, s core.ResourceStore) {
			r.Outputs["Computed"] = r.Spec["Name"].(string) + "-out"
		},
	})
	reg.Register(&core.ResourceSchema{
		Type:     "child",
		IDPrefix: "ch",
		SpecFields: []core.FieldDef{
			{Name: "ParentRef", Type: "ref", Required: true, RefType: "parent"},
			{Name: "Label", Type: "string", Required: false},
		},
		StatusDefaults: map[string]any{"State": "pending"},
	})
	return core.NewStore(reg)
}

func TestStoreIntegrationLifecycle(t *testing.T) {
	s := newIntegrationStore()

	// Create parent
	parent, err := s.Create("parent", "p1", map[string]any{"Name": "alpha"})
	if err != nil {
		t.Fatalf("Create parent: %v", err)
	}

	// Create child with ref
	child, err := s.Create("child", "c1", map[string]any{
		"ParentRef": parent.URN,
		"Label":     "first-child",
	})
	if err != nil {
		t.Fatalf("Create child: %v", err)
	}

	// Set tags on both
	s.SetTags(parent.URN, map[string]string{"env": "prod", "team": "infra"})
	s.SetTags(child.URN, map[string]string{"env": "prod", "role": "worker"})

	// FilterResources by Spec field
	results := s.FilterResources("parent", []core.Filter{
		{Field: "Spec.Name", Values: []string{"alpha"}},
	})
	if len(results) != 1 {
		t.Fatalf("FilterResources by Spec.Name: expected 1, got %d", len(results))
	}

	// FilterByTag
	tagged := s.FilterByTag("child", "env", "prod")
	if len(tagged) != 1 {
		t.Fatalf("FilterByTag: expected 1, got %d", len(tagged))
	}

	// Update parent Spec, verify Outputs recomputed
	updated, err := s.Update(parent.URN, map[string]any{"Name": "beta"})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Outputs["Computed"] != "beta-out" {
		t.Errorf("Outputs.Computed = %v, want %q", updated.Outputs["Computed"], "beta-out")
	}

	// Verify tags survived update
	tags, _ := s.GetTags(parent.URN)
	if tags["env"] != "prod" {
		t.Error("tags should survive update")
	}

	// Delete child then parent
	if err := s.Delete(child.URN); err != nil {
		t.Fatalf("Delete child: %v", err)
	}
	if err := s.Delete(parent.URN); err != nil {
		t.Fatalf("Delete parent: %v", err)
	}

	if s.Count() != 0 {
		t.Errorf("store should be empty, got %d", s.Count())
	}
}

func TestStoreIntegrationDependencyEnforcement(t *testing.T) {
	s := newIntegrationStore()

	parent, _ := s.Create("parent", "p1", map[string]any{"Name": "alpha"})
	s.Create("child", "c1", map[string]any{"ParentRef": parent.URN})

	// Attempt to delete parent with child still present
	err := s.Delete(parent.URN)
	if err == nil {
		t.Fatal("Delete parent with dependent child should fail")
	}
	var de *core.DependencyError
	if !errors.As(err, &de) {
		t.Fatalf("expected DependencyError, got %T: %v", err, err)
	}
}

func TestStoreIntegrationConcurrentCreates(t *testing.T) {
	s := newIntegrationStore()

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Create("parent", "", map[string]any{"Name": "concurrent"})
			if err != nil {
				t.Errorf("concurrent Create: %v", err)
			}
		}()
	}
	wg.Wait()

	if s.Count() != 100 {
		t.Errorf("Count = %d, want 100", s.Count())
	}
}
