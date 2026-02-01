package integration

import (
	"errors"
	"sync"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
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

func newResourceStore() *core.Store {
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	return core.NewStore(reg)
}

func TestNetworkIntegrationLifecycle(t *testing.T) {
	s := newResourceStore()

	// Create network → auto-creates default RT + default SG (3 resources)
	net, err := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	if err != nil {
		t.Fatalf("Create network: %v", err)
	}
	if s.Count() != 3 {
		t.Fatalf("after network create: Count = %d, want 3", s.Count())
	}

	// Create 2 subnets in different AZs
	sub1, err := s.Create("subnet", "sub-a", map[string]any{
		"NetworkRef":       net.URN,
		"CIDRBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	})
	if err != nil {
		t.Fatalf("Create subnet1: %v", err)
	}
	sub2, err := s.Create("subnet", "sub-b", map[string]any{
		"NetworkRef":       net.URN,
		"CIDRBlock":        "10.0.2.0/24",
		"AvailabilityZone": "us-east-1b",
	})
	if err != nil {
		t.Fatalf("Create subnet2: %v", err)
	}

	// Verify all refs resolve
	if sub1.Spec["NetworkRef"] != net.URN {
		t.Errorf("sub1 NetworkRef = %v, want %v", sub1.Spec["NetworkRef"], net.URN)
	}

	// Attempt delete network with subnets → DependencyError
	err = s.Delete(net.URN)
	if err == nil {
		t.Fatal("Delete network with subnets should fail")
	}
	var de *core.DependencyError
	if !errors.As(err, &de) {
		t.Fatalf("expected DependencyError, got %T: %v", err, err)
	}

	// Delete subnets
	if err := s.Delete(sub1.URN); err != nil {
		t.Fatalf("Delete sub1: %v", err)
	}
	if err := s.Delete(sub2.URN); err != nil {
		t.Fatalf("Delete sub2: %v", err)
	}

	// Delete network (cascades default RT + SG)
	if err := s.Delete(net.URN); err != nil {
		t.Fatalf("Delete network: %v", err)
	}

	if s.Count() != 0 {
		t.Errorf("store should be empty, got %d", s.Count())
	}
}

func TestNetworkingGraphIntegration(t *testing.T) {
	s := newResourceStore()

	// Network → 2 subnets → IGW → custom RT → 2 RTAs → SG with rules
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	sub1, _ := s.Create("subnet", "sub-a", map[string]any{
		"NetworkRef": net.URN, "CIDRBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	})
	sub2, _ := s.Create("subnet", "sub-b", map[string]any{
		"NetworkRef": net.URN, "CIDRBlock": "10.0.2.0/24", "AvailabilityZone": "us-east-1b",
	})
	igw, _ := s.Create("internet-gateway", "igw1", map[string]any{})
	rt, _ := s.Create("route-table", "custom-rt", map[string]any{"NetworkRef": net.URN})
	rta1, _ := s.Create("route-table-association", "rta1", map[string]any{
		"SubnetRef": sub1.URN, "RouteTableRef": rt.URN,
	})
	rta2, _ := s.Create("route-table-association", "rta2", map[string]any{
		"SubnetRef": sub2.URN, "RouteTableRef": rt.URN,
	})
	sg, _ := s.Create("security-group", "web-sg", map[string]any{
		"NetworkRef": net.URN,
		"IngressRules": []map[string]any{
			{"Protocol": "tcp", "FromPort": 80, "ToPort": 80, "CIDRBlocks": []string{"0.0.0.0/0"}},
		},
		"EgressRules": []map[string]any{
			{"Protocol": "-1", "FromPort": 0, "ToPort": 0, "CIDRBlocks": []string{"0.0.0.0/0"}},
		},
	})

	// Verify outputs
	if sub1.Outputs["AvailabilityZoneID"] != "use1-az1" {
		t.Errorf("sub1 AZ ID wrong: %v", sub1.Outputs["AvailabilityZoneID"])
	}
	ruleIDs := sg.Outputs["RuleIDs"].([]string)
	if len(ruleIDs) != 2 {
		t.Errorf("expected 2 rule IDs, got %d", len(ruleIDs))
	}

	// Delete in reverse dependency order
	for _, urn := range []string{sg.URN, rta2.URN, rta1.URN, rt.URN, igw.URN, sub2.URN, sub1.URN, net.URN} {
		if err := s.Delete(urn); err != nil {
			t.Fatalf("Delete %s: %v", urn, err)
		}
	}

	if s.Count() != 0 {
		t.Errorf("store should be empty, got %d", s.Count())
	}
}
