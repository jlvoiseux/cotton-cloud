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

func TestIGWLifecycle(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	// Create VPC
	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	// Create IGW
	igwResult, err := m.Handle("CreateInternetGateway", map[string]any{}, store, id)
	if err != nil {
		t.Fatalf("CreateInternetGateway error: %v", err)
	}
	igw := igwResult.(*CreateIGWResult)
	if igw.InternetGatewayId == "" {
		t.Fatal("IGW ID is empty")
	}
	// Should have no attachments initially
	if len(igw.AttachmentSet.Items) != 0 {
		t.Errorf("expected 0 attachments, got %d", len(igw.AttachmentSet.Items))
	}

	// Attach
	_, err = m.Handle("AttachInternetGateway", map[string]any{
		"InternetGatewayId": igw.InternetGatewayId,
		"VpcId":             vpcID,
	}, store, id)
	if err != nil {
		t.Fatalf("AttachInternetGateway error: %v", err)
	}

	// Describe - should show attachment
	descResult, _ := m.Handle("DescribeInternetGateways", map[string]any{
		"InternetGatewayId": igw.InternetGatewayId,
	}, store, id)
	igws := descResult.(*DescribeIGWsResult)
	if len(igws.Items) != 1 {
		t.Fatalf("expected 1 IGW, got %d", len(igws.Items))
	}
	if len(igws.Items[0].AttachmentSet.Items) != 1 {
		t.Errorf("expected 1 attachment, got %d", len(igws.Items[0].AttachmentSet.Items))
	}

	// Detach
	_, err = m.Handle("DetachInternetGateway", map[string]any{
		"InternetGatewayId": igw.InternetGatewayId,
		"VpcId":             vpcID,
	}, store, id)
	if err != nil {
		t.Fatalf("DetachInternetGateway error: %v", err)
	}

	// Delete IGW
	_, err = m.Handle("DeleteInternetGateway", map[string]any{
		"InternetGatewayId": igw.InternetGatewayId,
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteInternetGateway error: %v", err)
	}
}

func TestEIPLifecycle(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	// Allocate
	result, err := m.Handle("AllocateAddress", map[string]any{"Domain": "vpc"}, store, id)
	if err != nil {
		t.Fatalf("AllocateAddress error: %v", err)
	}
	eip := result.(*AllocateAddressResult)
	if eip.AllocationId == "" {
		t.Fatal("AllocationId is empty")
	}
	if eip.PublicIp == "" {
		t.Fatal("PublicIp is empty")
	}
	if eip.Domain != "vpc" {
		t.Errorf("Domain = %q, want vpc", eip.Domain)
	}

	// Describe
	descResult, err := m.Handle("DescribeAddresses", map[string]any{
		"AllocationId": eip.AllocationId,
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeAddresses error: %v", err)
	}
	addrs := descResult.(*DescribeAddressesResult)
	if len(addrs.Items) != 1 {
		t.Fatalf("expected 1 address, got %d", len(addrs.Items))
	}

	// Release
	_, err = m.Handle("ReleaseAddress", map[string]any{
		"AllocationId": eip.AllocationId,
	}, store, id)
	if err != nil {
		t.Fatalf("ReleaseAddress error: %v", err)
	}
}

func TestNATGatewayLifecycle(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	// Setup: VPC + Subnet + EIP
	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	subResult, _ := m.Handle("CreateSubnet", map[string]any{
		"VpcId": vpcID, "CidrBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	}, store, id)
	subnetID := subResult.(*CreateSubnetResult).SubnetId

	eipResult, _ := m.Handle("AllocateAddress", map[string]any{"Domain": "vpc"}, store, id)
	allocID := eipResult.(*AllocateAddressResult).AllocationId

	// Create NAT GW
	result, err := m.Handle("CreateNatGateway", map[string]any{
		"SubnetId":     subnetID,
		"AllocationId": allocID,
	}, store, id)
	if err != nil {
		t.Fatalf("CreateNatGateway error: %v", err)
	}
	nat := result.(*CreateNatGatewayResult)
	if nat.State != "available" {
		t.Errorf("State = %q, want available", nat.State)
	}
	if nat.NatGatewayId == "" {
		t.Fatal("NatGatewayId is empty")
	}

	// Describe
	descResult, err := m.Handle("DescribeNatGateways", map[string]any{
		"NatGatewayId": nat.NatGatewayId,
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeNatGateways error: %v", err)
	}
	nats := descResult.(*DescribeNatGatewaysResult)
	if len(nats.Items) != 1 {
		t.Fatalf("expected 1 NAT GW, got %d", len(nats.Items))
	}

	// Delete
	_, err = m.Handle("DeleteNatGateway", map[string]any{
		"NatGatewayId": nat.NatGatewayId,
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteNatGateway error: %v", err)
	}
}

func TestDescribeRouteTablesMainFilter(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	// Create VPC - this auto-creates default RT
	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	// DescribeRouteTables with association.main=true and vpc-id filter
	descResult, err := m.Handle("DescribeRouteTables", map[string]any{
		"Filter": []any{
			map[string]any{"Name": "association.main", "Value": []any{"true"}},
			map[string]any{"Name": "vpc-id", "Value": []any{vpcID}},
		},
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeRouteTables error: %v", err)
	}
	rts := descResult.(*DescribeRouteTablesResult)
	if len(rts.Items) != 1 {
		t.Fatalf("expected 1 default RT, got %d", len(rts.Items))
	}
	if rts.Items[0].VpcId != vpcID {
		t.Errorf("VpcId = %q, want %q", rts.Items[0].VpcId, vpcID)
	}
	// Should have a main association
	hasMain := false
	for _, a := range rts.Items[0].AssociationSet.Items {
		if a.Main {
			hasMain = true
		}
	}
	if !hasMain {
		t.Error("default RT should have main association")
	}
}

func TestCreateRouteWithIGW(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	igwResult, _ := m.Handle("CreateInternetGateway", map[string]any{}, store, id)
	igwID := igwResult.(*CreateIGWResult).InternetGatewayId

	m.Handle("AttachInternetGateway", map[string]any{"InternetGatewayId": igwID, "VpcId": vpcID}, store, id)

	rtResult, _ := m.Handle("CreateRouteTable", map[string]any{"VpcId": vpcID}, store, id)
	rtbID := rtResult.(*CreateRouteTableResult).RouteTableId

	_, err := m.Handle("CreateRoute", map[string]any{
		"RouteTableId":         rtbID,
		"DestinationCidrBlock": "0.0.0.0/0",
		"GatewayId":            igwID,
	}, store, id)
	if err != nil {
		t.Fatalf("CreateRoute error: %v", err)
	}

	// Describe to verify route
	descResult, _ := m.Handle("DescribeRouteTables", map[string]any{"RouteTableId": rtbID}, store, id)
	rts := descResult.(*DescribeRouteTablesResult)
	if len(rts.Items) != 1 {
		t.Fatalf("expected 1 RT, got %d", len(rts.Items))
	}
	foundIGWRoute := false
	for _, route := range rts.Items[0].RouteSet.Items {
		if route.DestinationCidrBlock == "0.0.0.0/0" && route.GatewayId == igwID {
			foundIGWRoute = true
		}
	}
	if !foundIGWRoute {
		t.Error("expected route to IGW")
	}
}

func TestAssociateDisassociateRouteTable(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	subResult, _ := m.Handle("CreateSubnet", map[string]any{
		"VpcId": vpcID, "CidrBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	}, store, id)
	subnetID := subResult.(*CreateSubnetResult).SubnetId

	rtResult, _ := m.Handle("CreateRouteTable", map[string]any{"VpcId": vpcID}, store, id)
	rtbID := rtResult.(*CreateRouteTableResult).RouteTableId

	// Associate
	assocResult, err := m.Handle("AssociateRouteTable", map[string]any{
		"RouteTableId": rtbID,
		"SubnetId":     subnetID,
	}, store, id)
	if err != nil {
		t.Fatalf("AssociateRouteTable error: %v", err)
	}
	assocID := assocResult.(*AssociateRouteTableResult).AssociationId
	if assocID == "" {
		t.Fatal("AssociationId is empty")
	}

	// Disassociate
	_, err = m.Handle("DisassociateRouteTable", map[string]any{
		"AssociationId": assocID,
	}, store, id)
	if err != nil {
		t.Fatalf("DisassociateRouteTable error: %v", err)
	}

	// Verify RTA deleted
	rtas := store.List("route-table-association")
	if len(rtas) != 0 {
		t.Errorf("expected 0 RTAs, got %d", len(rtas))
	}
}

func TestSecurityGroupLifecycle(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	// Create SG
	sgResult, err := m.Handle("CreateSecurityGroup", map[string]any{
		"VpcId":            vpcID,
		"GroupName":        "test-sg",
		"GroupDescription": "Test SG",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateSecurityGroup error: %v", err)
	}
	sgID := sgResult.(*CreateSecurityGroupResult).GroupId

	// Describe - should be empty rules
	descResult, _ := m.Handle("DescribeSecurityGroups", map[string]any{"GroupId": sgID}, store, id)
	sgs := descResult.(*DescribeSecurityGroupsResult)
	if len(sgs.Items) != 1 {
		t.Fatalf("expected 1 SG, got %d", len(sgs.Items))
	}
	if len(sgs.Items[0].IpPermissions.Items) != 0 {
		t.Errorf("expected 0 ingress rules, got %d", len(sgs.Items[0].IpPermissions.Items))
	}

	// Authorize ingress
	_, err = m.Handle("AuthorizeSecurityGroupIngress", map[string]any{
		"GroupId": sgID,
		"IpPermissions": []any{
			map[string]any{
				"IpProtocol": "tcp",
				"FromPort":   "80",
				"ToPort":     "80",
				"IpRanges":   []any{map[string]any{"CidrIp": "0.0.0.0/0"}},
			},
		},
	}, store, id)
	if err != nil {
		t.Fatalf("AuthorizeIngress error: %v", err)
	}

	// Describe again - should have 1 ingress rule
	descResult, _ = m.Handle("DescribeSecurityGroups", map[string]any{"GroupId": sgID}, store, id)
	sgs = descResult.(*DescribeSecurityGroupsResult)
	if len(sgs.Items[0].IpPermissions.Items) != 1 {
		t.Errorf("expected 1 ingress rule, got %d", len(sgs.Items[0].IpPermissions.Items))
	}

	// DescribeSecurityGroupRules
	rulesResult, _ := m.Handle("DescribeSecurityGroupRules", map[string]any{
		"Filter": []any{
			map[string]any{"Name": "group-id", "Value": []any{sgID}},
		},
	}, store, id)
	rules := rulesResult.(*DescribeSecurityGroupRulesResult)
	if len(rules.Items) == 0 {
		t.Error("expected at least 1 rule")
	}
}

func TestCreateTagsOnVpc(t *testing.T) {
	m := NewEC2Mapper()
	store := newTestStore()
	id := testIdentity()

	vpcResult, _ := m.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	// CreateTags
	_, err := m.Handle("CreateTags", map[string]any{
		"ResourceId": []any{vpcID},
		"Tag":        []any{map[string]any{"Key": "Name", "Value": "my-vpc"}},
	}, store, id)
	if err != nil {
		t.Fatalf("CreateTags error: %v", err)
	}

	// Verify tags via DescribeVpcs
	descResult, _ := m.Handle("DescribeVpcs", map[string]any{"VpcId": vpcID}, store, id)
	vpcs := descResult.(*DescribeVpcsResult)
	if len(vpcs.Items) != 1 {
		t.Fatalf("expected 1 VPC")
	}
	foundTag := false
	for _, tag := range vpcs.Items[0].TagSet.Items {
		if tag.Key == "Name" && tag.Value == "my-vpc" {
			foundTag = true
		}
	}
	if !foundTag {
		t.Error("expected Name tag on VPC")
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
