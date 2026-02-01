package resources

import (
	"errors"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestIGWWithoutNetwork(t *testing.T) {
	s := newTestStore()
	igw, err := s.Create("internet-gateway", "igw1", map[string]any{})
	if err != nil {
		t.Fatalf("Create IGW: %v", err)
	}
	if igw.Status["State"] != "detached" {
		t.Errorf("State = %v, want detached", igw.Status["State"])
	}
}

func TestIGWAttachToNetwork(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	igw, _ := s.Create("internet-gateway", "igw1", map[string]any{})

	// Attach by updating with NetworkRef
	updated, err := s.Update(igw.URN, map[string]any{"NetworkRef": net.URN})
	if err != nil {
		t.Fatalf("Update IGW: %v", err)
	}
	// ComputeOutputs should update state
	if updated.Status["State"] != "available" {
		t.Errorf("State = %v, want available", updated.Status["State"])
	}
}

func TestElasticAddress(t *testing.T) {
	s := newTestStore()
	eip, err := s.Create("elastic-address", "eip1", map[string]any{})
	if err != nil {
		t.Fatalf("Create EIP: %v", err)
	}
	if eip.Outputs["PublicIP"] == nil {
		t.Error("PublicIP should be set")
	}
	if eip.Outputs["AllocationID"] == nil {
		t.Error("AllocationID should be set")
	}
}

func TestNATGatewayValid(t *testing.T) {
	s := newTestStore()
	net, _ := s.Create("network", "vpc1", map[string]any{"CIDRBlock": "10.0.0.0/16"})
	sub, _ := s.Create("subnet", "sub1", map[string]any{
		"NetworkRef":       net.URN,
		"CIDRBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	})
	eip, _ := s.Create("elastic-address", "eip1", map[string]any{})

	natgw, err := s.Create("nat-gateway", "nat1", map[string]any{
		"SubnetRef":         sub.URN,
		"ElasticAddressRef": eip.URN,
	})
	if err != nil {
		t.Fatalf("Create NAT GW: %v", err)
	}
	if natgw.Status["State"] != "available" {
		t.Errorf("State = %v, want available", natgw.Status["State"])
	}
	if natgw.Outputs["PublicIP"] == nil {
		t.Error("PublicIP should be set from EIP")
	}
	if natgw.Outputs["NetworkInterfaceID"] == nil {
		t.Error("NetworkInterfaceID should be set")
	}
}

func TestNATGatewayMissingSubnet(t *testing.T) {
	s := newTestStore()
	eip, _ := s.Create("elastic-address", "eip1", map[string]any{})

	_, err := s.Create("nat-gateway", "nat1", map[string]any{
		"SubnetRef":         "urn:cotton:subnet/subnet-nonexist",
		"ElasticAddressRef": eip.URN,
	})
	if err == nil {
		t.Fatal("should fail with missing subnet ref")
	}
	var rnf *core.RefNotFoundError
	if !errors.As(err, &rnf) {
		t.Fatalf("expected RefNotFoundError, got %T: %v", err, err)
	}
}
