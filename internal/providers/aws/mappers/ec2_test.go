package mappers

import (
	"testing"
)

func TestCreateVpc(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	params := map[string]any{
		"CidrBlock": "10.0.0.0/16",
	}

	result, err := m.Handle("CreateVpc", params, store, id)
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}

	vpc := result.(*CreateVpcResult)
	if vpc.CidrBlock != "10.0.0.0/16" {
		t.Errorf("CidrBlock = %q, want 10.0.0.0/16", vpc.CidrBlock)
	}
	if vpc.State != "available" {
		t.Errorf("State = %q, want available", vpc.State)
	}
	if vpc.VpcId == "" {
		t.Error("VpcId is empty")
	}
	if vpc.InstanceTenancy != "default" {
		t.Errorf("InstanceTenancy = %q, want default", vpc.InstanceTenancy)
	}
	if vpc.IsDefault {
		t.Error("IsDefault should be false")
	}
	if vpc.OwnerId != "123456789012" {
		t.Errorf("OwnerId = %q, want 123456789012", vpc.OwnerId)
	}
	if vpc.DhcpOptionsId == "" {
		t.Error("DhcpOptionsId is empty")
	}
	if len(vpc.CidrBlockAssociationSet.Items) != 1 {
		t.Fatalf("CidrBlockAssociationSet has %d items, want 1", len(vpc.CidrBlockAssociationSet.Items))
	}
	assoc := vpc.CidrBlockAssociationSet.Items[0]
	if assoc.CidrBlock != "10.0.0.0/16" {
		t.Errorf("assoc CidrBlock = %q", assoc.CidrBlock)
	}
	if assoc.CidrBlockState.State != "associated" {
		t.Errorf("assoc state = %q", assoc.CidrBlockState.State)
	}

	// Verify 3 resources in store: network + default RT + default SG
	networks := store.List("network")
	rts := store.List("route-table")
	sgs := store.List("security-group")
	if len(networks) != 1 {
		t.Errorf("networks = %d, want 1", len(networks))
	}
	if len(rts) != 1 {
		t.Errorf("route-tables = %d, want 1", len(rts))
	}
	if len(sgs) != 1 {
		t.Errorf("security-groups = %d, want 1", len(sgs))
	}

	// Verify AWS IDs were assigned to default RT and SG
	if len(rts) > 0 && rts[0].ProviderID["aws"] == "" {
		t.Error("default route-table has no AWS ID")
	}
	if len(sgs) > 0 && sgs[0].ProviderID["aws"] == "" {
		t.Error("default security-group has no AWS ID")
	}
}

func TestDescribeVpcsWithFilter(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	// Create a VPC
	result, err := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	if err != nil {
		t.Fatalf("CreateVpc error: %v", err)
	}
	vpcID := result.(*CreateVpcResult).VpcId

	// Describe with vpc-id filter
	descResult, err := m.Handle("DescribeVpcs", map[string]any{
		"VpcId": vpcID,
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeVpcs error: %v", err)
	}
	vpcs := descResult.(*DescribeVpcsResult)
	if len(vpcs.Items) != 1 {
		t.Fatalf("DescribeVpcs returned %d items, want 1", len(vpcs.Items))
	}
	if vpcs.Items[0].VpcId != vpcID {
		t.Errorf("VpcId = %q, want %q", vpcs.Items[0].VpcId, vpcID)
	}

	// Describe with non-matching filter
	descResult2, err := m.Handle("DescribeVpcs", map[string]any{
		"VpcId": "vpc-nonexistent",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeVpcs error: %v", err)
	}
	vpcs2 := descResult2.(*DescribeVpcsResult)
	if len(vpcs2.Items) != 0 {
		t.Errorf("expected empty result, got %d items", len(vpcs2.Items))
	}
}

func TestModifyVpcAttribute(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	result, err := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	if err != nil {
		t.Fatalf("CreateVpc error: %v", err)
	}
	vpcID := result.(*CreateVpcResult).VpcId

	// Modify enableDnsHostnames
	_, err = m.Handle("ModifyVpcAttribute", map[string]any{
		"VpcId":              vpcID,
		"EnableDnsHostnames": map[string]any{"Value": "true"},
	}, store, id)
	if err != nil {
		t.Fatalf("ModifyVpcAttribute error: %v", err)
	}

	// Verify via DescribeVpcAttribute
	attrResult, err := m.Handle("DescribeVpcAttribute", map[string]any{
		"VpcId":     vpcID,
		"Attribute": "enableDnsHostnames",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeVpcAttribute error: %v", err)
	}
	attrResp := attrResult.(*DescribeVpcAttributeResult)
	if attrResp.EnableDnsHostnames == nil || !attrResp.EnableDnsHostnames.Value {
		t.Error("enableDnsHostnames should be true")
	}
}

func TestCreateSubnet(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	// Create VPC first
	vpcResult, err := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	if err != nil {
		t.Fatalf("CreateVpc error: %v", err)
	}
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	// Create subnet
	result, err := m.Handle("CreateSubnet", map[string]any{
		"VpcId":            vpcID,
		"CidrBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateSubnet error: %v", err)
	}

	subnet := result.(*CreateSubnetResult)
	if subnet.CidrBlock != "10.0.1.0/24" {
		t.Errorf("CidrBlock = %q", subnet.CidrBlock)
	}
	if subnet.VpcId != vpcID {
		t.Errorf("VpcId = %q, want %q", subnet.VpcId, vpcID)
	}
	if subnet.State != "available" {
		t.Errorf("State = %q", subnet.State)
	}
	if subnet.AvailabilityZone != "us-east-1a" {
		t.Errorf("AZ = %q", subnet.AvailabilityZone)
	}
	if subnet.SubnetId == "" {
		t.Error("SubnetId is empty")
	}

	// Verify core store has subnet with NetworkRef
	subnets := store.List("subnet")
	if len(subnets) != 1 {
		t.Fatalf("subnets = %d, want 1", len(subnets))
	}
	if _, ok := subnets[0].Spec["NetworkRef"].(string); !ok {
		t.Error("subnet should have NetworkRef in Spec")
	}
}

func TestCreateSubnetInvalidVpc(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	_, err := m.Handle("CreateSubnet", map[string]any{
		"VpcId":            "vpc-nonexistent",
		"CidrBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	}, store, id)
	if err == nil {
		t.Fatal("expected error for invalid VpcId")
	}
}

func TestDescribeSubnetsWithFilter(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	subResult, _ := m.Handle("CreateSubnet", map[string]any{
		"VpcId":            vpcID,
		"CidrBlock":        "10.0.1.0/24",
		"AvailabilityZone": "us-east-1a",
	}, store, id)
	subnetID := subResult.(*CreateSubnetResult).SubnetId

	descResult, err := m.Handle("DescribeSubnets", map[string]any{
		"SubnetId": subnetID,
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeSubnets error: %v", err)
	}
	subnets := descResult.(*DescribeSubnetsResult)
	if len(subnets.Items) != 1 {
		t.Fatalf("DescribeSubnets returned %d items, want 1", len(subnets.Items))
	}
	if subnets.Items[0].SubnetId != subnetID {
		t.Errorf("SubnetId = %q, want %q", subnets.Items[0].SubnetId, subnetID)
	}
}

func TestDescribeAvailabilityZones(t *testing.T) {
	m := NewEC2Mapper()
	id := testIdentity()

	result, err := m.Handle("DescribeAvailabilityZones", nil, newTestStore(), id)
	if err != nil {
		t.Fatalf("Handle error: %v", err)
	}
	azs := result.(*DescribeAZsResult)
	if len(azs.Items) != 3 {
		t.Fatalf("AZs = %d, want 3", len(azs.Items))
	}
	if azs.Items[0].ZoneName != "us-east-1a" {
		t.Errorf("first AZ = %q, want us-east-1a", azs.Items[0].ZoneName)
	}
	if azs.Items[0].ZoneId != "use1-az1" {
		t.Errorf("first zone ID = %q, want use1-az1", azs.Items[0].ZoneId)
	}
}
