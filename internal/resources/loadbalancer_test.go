package resources

import (
	"errors"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestLoadBalancerWithSubnets(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	sub1, _ := s.Create("subnet", "sub-a", map[string]any{
		"NetworkRef": net.URN, "CIDRBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	})
	sub2, _ := s.Create("subnet", "sub-b", map[string]any{
		"NetworkRef": net.URN, "CIDRBlock": "10.0.2.0/24", "AvailabilityZone": "us-east-1b",
	})

	lb, err := s.Create("load-balancer", "my-lb", map[string]any{
		"Name":       "my-lb",
		"SubnetRefs": []string{sub1.URN, sub2.URN},
	})
	if err != nil {
		t.Fatalf("Create LB: %v", err)
	}
	if lb.Status["State"] != "active" {
		t.Errorf("State = %v, want active", lb.Status["State"])
	}
	if lb.Outputs["CanonicalHostedZoneID"] == nil {
		t.Error("CanonicalHostedZoneID should be set")
	}
}

func TestTargetGroupWithNetwork(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})

	tg, err := s.Create("target-group", "my-tg", map[string]any{
		"Name":       "my-tg",
		"Port":       80,
		"Protocol":   "HTTP",
		"NetworkRef": net.URN,
	})
	if err != nil {
		t.Fatalf("Create TG: %v", err)
	}
	if tg.Spec["TargetType"] != "ip" {
		t.Errorf("TargetType = %v, want ip", tg.Spec["TargetType"])
	}
}

func TestListenerWithLBAndTG(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	sub1, _ := s.Create("subnet", "sub-a", map[string]any{
		"NetworkRef": net.URN, "CIDRBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	})
	sub2, _ := s.Create("subnet", "sub-b", map[string]any{
		"NetworkRef": net.URN, "CIDRBlock": "10.0.2.0/24", "AvailabilityZone": "us-east-1b",
	})

	lb, _ := s.Create("load-balancer", "my-lb", map[string]any{
		"Name":       "my-lb",
		"SubnetRefs": []string{sub1.URN, sub2.URN},
	})

	_, err := s.Create("listener", "my-listener", map[string]any{
		"LoadBalancerRef": lb.URN,
		"Port":            80,
		"Protocol":        "HTTP",
		"DefaultActions":  []map[string]any{{"Type": "forward"}},
	})
	if err != nil {
		t.Fatalf("Create listener: %v", err)
	}
}

func TestListenerMissingLBRef(t *testing.T) {
	s := newTestStore()
	_, err := s.Create("listener", "my-listener", map[string]any{
		"LoadBalancerRef": "urn:cotton:load-balancer/lb-nonexist",
		"Port":            80,
		"Protocol":        "HTTP",
		"DefaultActions":  []map[string]any{{"Type": "forward"}},
	})
	if err == nil {
		t.Fatal("should fail with missing LB ref")
	}
	var rnf *core.RefNotFoundError
	if !errors.As(err, &rnf) {
		t.Fatalf("expected RefNotFoundError, got %T: %v", err, err)
	}
}
