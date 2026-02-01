package core

import "testing"

func newFilterTestStore() *Store {
	reg := NewSchemaRegistry()
	reg.Register(&ResourceSchema{
		Type:     "item",
		IDPrefix: "item",
		SpecFields: []FieldDef{
			{Name: "CIDRBlock", Type: "string", Required: false},
			{Name: "Region", Type: "string", Required: false},
		},
		StatusDefaults: map[string]any{"State": "available"},
	})
	return NewStore(reg)
}

func TestFilterBySpec(t *testing.T) {
	s := newFilterTestStore()
	s.Create("item", "a", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	s.Create("item", "b", map[string]any{"CIDRBlock": "172.16.0.0/12"})

	results := s.FilterResources("item", []Filter{
		{Field: "Spec.CIDRBlock", Values: []string{"10.0.0.0/16"}},
	})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Name != "a" {
		t.Errorf("expected item 'a', got %q", results[0].Name)
	}
}

func TestFilterByStatus(t *testing.T) {
	s := newFilterTestStore()
	s.Create("item", "a", map[string]any{})

	results := s.FilterResources("item", []Filter{
		{Field: "Status.State", Values: []string{"available"}},
	})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
}

func TestFilterByTags(t *testing.T) {
	s := newFilterTestStore()
	r1, _ := s.Create("item", "a", map[string]any{})
	r1.Tags["Name"] = "web-server"
	r2, _ := s.Create("item", "b", map[string]any{})
	r2.Tags["Name"] = "db-server"

	results := s.FilterResources("item", []Filter{
		{Field: "Tags.Name", Values: []string{"web-server"}},
	})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Name != "a" {
		t.Errorf("expected item 'a', got %q", results[0].Name)
	}
}

func TestFilterByProviderID(t *testing.T) {
	s := newFilterTestStore()
	r, _ := s.Create("item", "a", map[string]any{})
	r.ProviderID["aws"] = "vpc-abc123"

	results := s.FilterResources("item", []Filter{
		{Field: "ProviderID.aws", Values: []string{"vpc-abc123"}},
	})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
}

func TestFilterMultiValue(t *testing.T) {
	s := newFilterTestStore()
	s.Create("item", "a", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	s.Create("item", "b", map[string]any{"CIDRBlock": "172.16.0.0/12"})
	s.Create("item", "c", map[string]any{"CIDRBlock": "192.168.0.0/16"})

	results := s.FilterResources("item", []Filter{
		{Field: "Spec.CIDRBlock", Values: []string{"10.0.0.0/16", "192.168.0.0/16"}},
	})
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
}

func TestFilterMultipleFiltersAND(t *testing.T) {
	s := newFilterTestStore()
	s.Create("item", "a", map[string]any{"CIDRBlock": "10.0.0.0/16", "Region": "us-east-1"})
	s.Create("item", "b", map[string]any{"CIDRBlock": "10.0.0.0/16", "Region": "eu-west-1"})

	results := s.FilterResources("item", []Filter{
		{Field: "Spec.CIDRBlock", Values: []string{"10.0.0.0/16"}},
		{Field: "Spec.Region", Values: []string{"us-east-1"}},
	})
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].Name != "a" {
		t.Errorf("expected item 'a', got %q", results[0].Name)
	}
}

func TestFilterEmptyResult(t *testing.T) {
	s := newFilterTestStore()
	s.Create("item", "a", map[string]any{"CIDRBlock": "10.0.0.0/16"})

	results := s.FilterResources("item", []Filter{
		{Field: "Spec.CIDRBlock", Values: []string{"172.16.0.0/12"}},
	})
	if len(results) != 0 {
		t.Fatalf("expected 0 results, got %d", len(results))
	}
}

func TestFilterNoFilters(t *testing.T) {
	s := newFilterTestStore()
	s.Create("item", "a", map[string]any{})
	s.Create("item", "b", map[string]any{})

	results := s.FilterResources("item", nil)
	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}
}
