package resources

import (
	"errors"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func newTestStore() *core.Store {
	reg := core.NewSchemaRegistry()
	RegisterAll(reg)
	return core.NewStore(reg)
}

func TestNetworkCreatesDefaults(t *testing.T) {
	s := newTestStore()

	net, err := s.Create("network", "vpc1", map[string]any{
		"CIDRBlock": "10.0.0.0/16",
	})
	if err != nil {
		t.Fatalf("Create network: %v", err)
	}

	// Should have 3 resources: network + default RT + default SG
	if s.Count() != 3 {
		t.Errorf("Count = %d, want 3", s.Count())
	}

	if net.Status["State"] != "available" {
		t.Errorf("State = %v, want available", net.Status["State"])
	}
	if net.Outputs["DefaultRouteTableID"] == nil {
		t.Error("DefaultRouteTableID should be set")
	}
	if net.Outputs["DefaultSecurityGroupID"] == nil {
		t.Error("DefaultSecurityGroupID should be set")
	}
	if net.Outputs["MainRouteTableID"] == nil {
		t.Error("MainRouteTableID should be set")
	}
	if net.Outputs["CIDRAssociationID"] == nil {
		t.Error("CIDRAssociationID should be set")
	}
	if net.Outputs["DHCPOptionsID"] == nil {
		t.Error("DHCPOptionsID should be set")
	}
	if net.Outputs["OwnerID"] != "123456789012" {
		t.Errorf("OwnerID = %v, want 123456789012", net.Outputs["OwnerID"])
	}
}

func TestSubnetWithValidNetwork(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})

	sub, err := s.Create("subnet", "sub1", map[string]any{
		"NetworkRef":       net.URN,
		"CIDRBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	})
	if err != nil {
		t.Fatalf("Create subnet: %v", err)
	}
	if sub.Status["State"] != "available" {
		t.Errorf("State = %v, want available", sub.Status["State"])
	}
	if sub.Outputs["AvailabilityZoneID"] != "use1-az1" {
		t.Errorf("AvailabilityZoneID = %v, want use1-az1", sub.Outputs["AvailabilityZoneID"])
	}
	// /24 = 256 - 5 = 251
	if sub.Status["AvailableIPCount"] != 251 {
		t.Errorf("AvailableIPCount = %v, want 251", sub.Status["AvailableIPCount"])
	}
}

func TestSubnetInvalidNetworkRef(t *testing.T) {
	s := newTestStore()
	_, err := s.Create("subnet", "sub1", map[string]any{
		"NetworkRef":       "urn:cotton:network/net-nonexist",
		"CIDRBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	})
	if err == nil {
		t.Fatal("should fail with invalid network ref")
	}
	var rnf *core.RefNotFoundError
	if !errors.As(err, &rnf) {
		t.Fatalf("expected RefNotFoundError, got %T: %v", err, err)
	}
}

func TestDeleteNetworkCascadesDefaults(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})

	if err := s.Delete(net.URN); err != nil {
		t.Fatalf("Delete network: %v", err)
	}
	if s.Count() != 0 {
		t.Errorf("Count = %d, want 0 (default RT and SG should be deleted)", s.Count())
	}
}

func TestDeleteNetworkWithSubnet(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	s.Create("subnet", "sub1", map[string]any{
		"NetworkRef":       net.URN,
		"CIDRBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	})

	err := s.Delete(net.URN)
	if err == nil {
		t.Fatal("Delete network with subnet should fail")
	}
	var de *core.DependencyError
	if !errors.As(err, &de) {
		t.Fatalf("expected DependencyError, got %T: %v", err, err)
	}
}
