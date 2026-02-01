package resources

import (
	"testing"
)

func TestRouteTableWithNetworkRef(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})

	rt, err := s.Create("route-table", "custom-rt", map[string]any{
		"NetworkRef": net.URN,
	})
	if err != nil {
		t.Fatalf("Create route-table: %v", err)
	}
	if rt.Status["State"] != "active" {
		t.Errorf("State = %v, want active", rt.Status["State"])
	}
}

func TestRouteTableAssociation(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	sub, _ := s.Create("subnet", "sub1", map[string]any{
		"NetworkRef":       net.URN,
		"CIDRBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	})
	rt, _ := s.Create("route-table", "custom-rt", map[string]any{
		"NetworkRef": net.URN,
	})

	rta, err := s.Create("route-table-association", "rta1", map[string]any{
		"SubnetRef":    sub.URN,
		"RouteTableRef": rt.URN,
	})
	if err != nil {
		t.Fatalf("Create RTA: %v", err)
	}
	if rta.Spec["SubnetRef"] != sub.URN {
		t.Errorf("SubnetRef = %v, want %v", rta.Spec["SubnetRef"], sub.URN)
	}
}

func TestSecurityGroupWithRules(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})

	sg, err := s.Create("security-group", "my-sg", map[string]any{
		"NetworkRef":  net.URN,
		"Description": "web server SG",
		"IngressRules": []map[string]any{
			{
				"Protocol":   "tcp",
				"FromPort":   80,
				"ToPort":     80,
				"CIDRBlocks": []string{"0.0.0.0/0"},
			},
			{
				"Protocol":   "tcp",
				"FromPort":   443,
				"ToPort":     443,
				"CIDRBlocks": []string{"0.0.0.0/0"},
			},
		},
		"EgressRules": []map[string]any{
			{
				"Protocol":   "-1",
				"FromPort":   0,
				"ToPort":     0,
				"CIDRBlocks": []string{"0.0.0.0/0"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Create SG: %v", err)
	}

	ruleIDs, ok := sg.Outputs["RuleIDs"].([]string)
	if !ok {
		t.Fatal("RuleIDs should be []string")
	}
	// 2 ingress + 1 egress = 3 rules
	if len(ruleIDs) != 3 {
		t.Errorf("RuleIDs len = %d, want 3", len(ruleIDs))
	}
}

func TestDefaultSGHasAllowAllEgress(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})

	sgID := net.Outputs["DefaultSecurityGroupID"].(string)
	sgURN := "urn:cotton:security-group/" + sgID
	sg, err := s.Get(sgURN)
	if err != nil {
		t.Fatalf("Get default SG: %v", err)
	}

	egress, ok := sg.Spec["EgressRules"].([]map[string]any)
	if !ok || len(egress) == 0 {
		t.Fatal("default SG should have egress rules")
	}
	if egress[0]["Protocol"] != "-1" {
		t.Errorf("default egress Protocol = %v, want '-1'", egress[0]["Protocol"])
	}
}
