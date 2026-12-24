package ec2_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
)

func filter(name string, values ...string) types.Filter {
	return types.Filter{Name: sdkaws.String(name), Values: values}
}

func newVPC(t *testing.T, c *sdkec2.Client, cidr string) string {
	t.Helper()
	out, err := c.CreateVpc(context.Background(), &sdkec2.CreateVpcInput{CidrBlock: sdkaws.String(cidr)})
	if err != nil {
		t.Fatal(err)
	}
	return *out.Vpc.VpcId
}

func newSubnet(t *testing.T, c *sdkec2.Client, vpc, cidr string) string {
	t.Helper()
	out, err := c.CreateSubnet(context.Background(), &sdkec2.CreateSubnetInput{VpcId: &vpc, CidrBlock: sdkaws.String(cidr)})
	if err != nil {
		t.Fatal(err)
	}
	return *out.Subnet.SubnetId
}

func tcp(port int32, cidr string) types.IpPermission {
	return types.IpPermission{IpProtocol: sdkaws.String("tcp"), FromPort: sdkaws.Int32(port), ToPort: sdkaws.Int32(port),
		IpRanges: []types.IpRange{{CidrIp: sdkaws.String(cidr), Description: sdkaws.String("web")}}}
}

// TestSecurityGroups follows what aws_security_group and
// aws_vpc_security_group_*_rule do.
func TestSecurityGroups(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	vpc := newVPC(t, c, "10.0.0.0/16")

	created, err := c.CreateSecurityGroup(ctx, &sdkec2.CreateSecurityGroupInput{
		GroupName: sdkaws.String("web"), Description: sdkaws.String("web servers"), VpcId: &vpc,
		TagSpecifications: []types.TagSpecification{{ResourceType: types.ResourceTypeSecurityGroup,
			Tags: []types.Tag{{Key: sdkaws.String("Name"), Value: sdkaws.String("web")}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sg := *created.GroupId
	if created.SecurityGroupArn == nil || len(created.Tags) != 1 {
		t.Errorf("create = %+v", created)
	}
	if _, err := c.CreateSecurityGroup(ctx, &sdkec2.CreateSecurityGroupInput{GroupName: sdkaws.String("web"), Description: sdkaws.String("x"), VpcId: &vpc}); code(err) != "InvalidGroup.Duplicate" {
		t.Errorf("duplicate name: %v", err)
	}

	// The provider removes the default egress rule, then the IPv6 one,
	// which does not exist.
	allIPv4 := types.IpPermission{IpProtocol: sdkaws.String("-1"), FromPort: sdkaws.Int32(0), ToPort: sdkaws.Int32(0),
		IpRanges: []types.IpRange{{CidrIp: sdkaws.String("0.0.0.0/0")}}}
	if _, err := c.RevokeSecurityGroupEgress(ctx, &sdkec2.RevokeSecurityGroupEgressInput{GroupId: &sg, IpPermissions: []types.IpPermission{allIPv4}}); err != nil {
		t.Fatal(err)
	}
	allIPv6 := types.IpPermission{IpProtocol: sdkaws.String("-1"), FromPort: sdkaws.Int32(0), ToPort: sdkaws.Int32(0),
		Ipv6Ranges: []types.Ipv6Range{{CidrIpv6: sdkaws.String("::/0")}}}
	if _, err := c.RevokeSecurityGroupEgress(ctx, &sdkec2.RevokeSecurityGroupEgressInput{GroupId: &sg, IpPermissions: []types.IpPermission{allIPv6}}); code(err) != "InvalidPermission.NotFound" {
		t.Errorf("revoke missing rule: %v", err)
	}

	// Inline rules.
	if _, err := c.AuthorizeSecurityGroupIngress(ctx, &sdkec2.AuthorizeSecurityGroupIngressInput{GroupId: &sg,
		IpPermissions: []types.IpPermission{tcp(443, "10.0.0.0/16"), tcp(80, "10.0.0.0/16")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AuthorizeSecurityGroupIngress(ctx, &sdkec2.AuthorizeSecurityGroupIngressInput{GroupId: &sg,
		IpPermissions: []types.IpPermission{tcp(443, "10.0.0.0/16")}}); code(err) != "InvalidPermission.Duplicate" {
		t.Errorf("duplicate rule: %v", err)
	}
	if _, err := c.AuthorizeSecurityGroupEgress(ctx, &sdkec2.AuthorizeSecurityGroupEgressInput{GroupId: &sg,
		IpPermissions: []types.IpPermission{allIPv4}}); err != nil {
		t.Fatal(err)
	}

	// A second group referencing the first.
	other, err := c.CreateSecurityGroup(ctx, &sdkec2.CreateSecurityGroupInput{GroupName: sdkaws.String("db"), Description: sdkaws.String("db"), VpcId: &vpc})
	if err != nil {
		t.Fatal(err)
	}
	rule, err := c.AuthorizeSecurityGroupIngress(ctx, &sdkec2.AuthorizeSecurityGroupIngressInput{GroupId: other.GroupId,
		IpPermissions: []types.IpPermission{{IpProtocol: sdkaws.String("tcp"), FromPort: sdkaws.Int32(5432), ToPort: sdkaws.Int32(5432),
			UserIdGroupPairs: []types.UserIdGroupPair{{GroupId: &sg}}}},
		TagSpecifications: []types.TagSpecification{{ResourceType: types.ResourceTypeSecurityGroupRule,
			Tags: []types.Tag{{Key: sdkaws.String("Name"), Value: sdkaws.String("from-web")}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rule.SecurityGroupRules) != 1 {
		t.Fatalf("rules = %+v", rule.SecurityGroupRules)
	}
	r := rule.SecurityGroupRules[0]
	if *r.FromPort != 5432 || *r.IsEgress || r.ReferencedGroupInfo == nil || *r.ReferencedGroupInfo.GroupId != sg || len(r.Tags) != 1 {
		t.Errorf("rule = %+v", r)
	}

	out, err := c.DescribeSecurityGroups(ctx, &sdkec2.DescribeSecurityGroupsInput{GroupIds: []string{sg}})
	if err != nil {
		t.Fatal(err)
	}
	g := out.SecurityGroups[0]
	if *g.GroupName != "web" || *g.VpcId != vpc || len(g.Tags) != 1 || len(g.IpPermissions) != 2 || len(g.IpPermissionsEgress) != 1 {
		t.Fatalf("group = %+v", g)
	}
	if p := g.IpPermissions[0]; *p.IpProtocol != "tcp" || *p.FromPort != 443 || *p.IpRanges[0].CidrIp != "10.0.0.0/16" || *p.IpRanges[0].Description != "web" {
		t.Errorf("ingress = %+v", p)
	}
	if p := g.IpPermissionsEgress[0]; *p.IpProtocol != "-1" || p.FromPort != nil {
		t.Errorf("egress = %+v", p)
	}
	all, _ := c.DescribeSecurityGroups(ctx, &sdkec2.DescribeSecurityGroupsInput{Filters: []types.Filter{filter("vpc-id", vpc)}})
	if len(all.SecurityGroups) != 3 {
		t.Errorf("%d groups in the VPC, want default + 2", len(all.SecurityGroups))
	}

	// The rule resources read, tag, modify and revoke by id.
	rules, err := c.DescribeSecurityGroupRules(ctx, &sdkec2.DescribeSecurityGroupRulesInput{SecurityGroupRuleIds: []string{*r.SecurityGroupRuleId}})
	if err != nil || len(rules.SecurityGroupRules) != 1 || *rules.SecurityGroupRules[0].GroupId != *other.GroupId {
		t.Fatalf("DescribeSecurityGroupRules = %+v, %v", rules, err)
	}
	if _, err := c.CreateTags(ctx, &sdkec2.CreateTagsInput{Resources: []string{*r.SecurityGroupRuleId}, Tags: []types.Tag{{Key: sdkaws.String("x"), Value: sdkaws.String("1")}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ModifySecurityGroupRules(ctx, &sdkec2.ModifySecurityGroupRulesInput{GroupId: other.GroupId,
		SecurityGroupRules: []types.SecurityGroupRuleUpdate{{SecurityGroupRuleId: r.SecurityGroupRuleId,
			SecurityGroupRule: &types.SecurityGroupRuleRequest{IpProtocol: sdkaws.String("tcp"), FromPort: sdkaws.Int32(5433), ToPort: sdkaws.Int32(5433),
				ReferencedGroupId: &sg, Description: sdkaws.String("pg")}}}}); err != nil {
		t.Fatal(err)
	}
	rules, _ = c.DescribeSecurityGroupRules(ctx, &sdkec2.DescribeSecurityGroupRulesInput{Filters: []types.Filter{filter("group-id", *other.GroupId)}})
	var got types.SecurityGroupRule
	for _, x := range rules.SecurityGroupRules {
		if *x.SecurityGroupRuleId == *r.SecurityGroupRuleId {
			got = x
		}
	}
	if got.FromPort == nil || *got.FromPort != 5433 || *got.Description != "pg" || len(got.Tags) != 2 {
		t.Errorf("modified rule = %+v", got)
	}

	// Referenced groups cannot go first.
	if _, err := c.DeleteSecurityGroup(ctx, &sdkec2.DeleteSecurityGroupInput{GroupId: &sg}); code(err) != "DependencyViolation" {
		t.Errorf("delete referenced group: %v", err)
	}
	if _, err := c.DeleteVpc(ctx, &sdkec2.DeleteVpcInput{VpcId: &vpc}); code(err) != "DependencyViolation" {
		t.Errorf("delete VPC with groups: %v", err)
	}
	if _, err := c.RevokeSecurityGroupIngress(ctx, &sdkec2.RevokeSecurityGroupIngressInput{GroupId: other.GroupId, SecurityGroupRuleIds: []string{*r.SecurityGroupRuleId}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DescribeSecurityGroupRules(ctx, &sdkec2.DescribeSecurityGroupRulesInput{SecurityGroupRuleIds: []string{*r.SecurityGroupRuleId}}); code(err) != "InvalidSecurityGroupRuleId.NotFound" {
		t.Errorf("revoked rule: %v", err)
	}
	for _, id := range []string{sg, *other.GroupId} {
		if _, err := c.DeleteSecurityGroup(ctx, &sdkec2.DeleteSecurityGroupInput{GroupId: sdkaws.String(id)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.DescribeSecurityGroups(ctx, &sdkec2.DescribeSecurityGroupsInput{GroupIds: []string{sg}}); code(err) != "InvalidGroup.NotFound" {
		t.Errorf("deleted group: %v", err)
	}
	def := "sg-" + vpc[len("vpc-"):]
	if _, err := c.DeleteSecurityGroup(ctx, &sdkec2.DeleteSecurityGroupInput{GroupId: &def}); code(err) != "CannotDelete" {
		t.Errorf("delete default group: %v", err)
	}
	if _, err := c.DeleteVpc(ctx, &sdkec2.DeleteVpcInput{VpcId: &vpc}); err != nil {
		t.Errorf("delete VPC: %v", err)
	}
}

// TestEgressRouting builds what the network module does: an internet
// gateway, a NAT gateway with an Elastic IP, public and private route
// tables; then destroys it in the provider's order.
func TestEgressRouting(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	vpc := newVPC(t, c, "10.10.0.0/16")
	public := newSubnet(t, c, vpc, "10.10.128.0/20")
	private := newSubnet(t, c, vpc, "10.10.0.0/20")

	igw, err := c.CreateInternetGateway(ctx, &sdkec2.CreateInternetGatewayInput{TagSpecifications: []types.TagSpecification{{
		ResourceType: types.ResourceTypeInternetGateway, Tags: []types.Tag{{Key: sdkaws.String("Name"), Value: sdkaws.String("dev")}}}}})
	if err != nil {
		t.Fatal(err)
	}
	igwID := *igw.InternetGateway.InternetGatewayId
	if _, err := c.AttachInternetGateway(ctx, &sdkec2.AttachInternetGatewayInput{InternetGatewayId: &igwID, VpcId: &vpc}); err != nil {
		t.Fatal(err)
	}
	igws, err := c.DescribeInternetGateways(ctx, &sdkec2.DescribeInternetGatewaysInput{Filters: []types.Filter{filter("attachment.vpc-id", vpc)}})
	if err != nil || len(igws.InternetGateways) != 1 || igws.InternetGateways[0].Attachments[0].State != types.AttachmentStatus("available") || len(igws.InternetGateways[0].Tags) != 1 {
		t.Fatalf("igw = %+v, %v", igws, err)
	}

	eip, err := c.AllocateAddress(ctx, &sdkec2.AllocateAddressInput{Domain: types.DomainTypeVpc})
	if err != nil {
		t.Fatal(err)
	}
	if *eip.PublicIp != "203.0.113.1" || eip.Domain != types.DomainTypeVpc {
		t.Errorf("eip = %+v", eip)
	}
	if _, err := c.CreateTags(ctx, &sdkec2.CreateTagsInput{Resources: []string{*eip.AllocationId}, Tags: []types.Tag{{Key: sdkaws.String("Name"), Value: sdkaws.String("nat")}}}); err != nil {
		t.Fatal(err)
	}
	attr, err := c.DescribeAddressesAttribute(ctx, &sdkec2.DescribeAddressesAttributeInput{AllocationIds: []string{*eip.AllocationId}, Attribute: types.AddressAttributeNameDomainName})
	if err != nil || len(attr.Addresses) != 1 {
		t.Errorf("DescribeAddressesAttribute = %+v, %v", attr, err)
	}

	nat, err := c.CreateNatGateway(ctx, &sdkec2.CreateNatGatewayInput{SubnetId: &public, AllocationId: eip.AllocationId})
	if err != nil {
		t.Fatal(err)
	}
	natID := *nat.NatGateway.NatGatewayId
	nats, err := c.DescribeNatGateways(ctx, &sdkec2.DescribeNatGatewaysInput{NatGatewayIds: []string{natID}})
	if err != nil || len(nats.NatGateways) != 1 {
		t.Fatalf("nat = %+v, %v", nats, err)
	}
	n := nats.NatGateways[0]
	if n.State != types.NatGatewayStateAvailable || *n.VpcId != vpc || *n.NatGatewayAddresses[0].PublicIp != "203.0.113.1" ||
		*n.NatGatewayAddresses[0].PrivateIp != "10.10.128.4" || *n.NatGatewayAddresses[0].AllocationId != *eip.AllocationId {
		t.Errorf("nat = %+v %+v", n, n.NatGatewayAddresses)
	}
	addrs, err := c.DescribeAddresses(ctx, &sdkec2.DescribeAddressesInput{AllocationIds: []string{*eip.AllocationId}})
	if err != nil || addrs.Addresses[0].AssociationId == nil || len(addrs.Addresses[0].Tags) != 1 {
		t.Errorf("address = %+v, %v", addrs, err)
	}
	if _, err := c.ReleaseAddress(ctx, &sdkec2.ReleaseAddressInput{AllocationId: eip.AllocationId}); code(err) != "InvalidIPAddress.InUse" {
		t.Errorf("release address in use: %v", err)
	}
	assoc := addrs.Addresses[0].AssociationId
	if _, err := c.DisassociateAddress(ctx, &sdkec2.DisassociateAddressInput{AssociationId: assoc}); code(err) != "OperationNotPermitted" {
		t.Errorf("disassociate a NAT gateway's address: %v", err)
	}

	// Route tables.
	pub, err := c.CreateRouteTable(ctx, &sdkec2.CreateRouteTableInput{VpcId: &vpc})
	if err != nil {
		t.Fatal(err)
	}
	pubID := *pub.RouteTable.RouteTableId
	if _, err := c.CreateRoute(ctx, &sdkec2.CreateRouteInput{RouteTableId: &pubID, DestinationCidrBlock: sdkaws.String("0.0.0.0/0"), GatewayId: &igwID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateRoute(ctx, &sdkec2.CreateRouteInput{RouteTableId: &pubID, DestinationCidrBlock: sdkaws.String("0.0.0.0/0"), GatewayId: &igwID}); code(err) != "RouteAlreadyExists" {
		t.Errorf("duplicate route: %v", err)
	}
	pubAssoc, err := c.AssociateRouteTable(ctx, &sdkec2.AssociateRouteTableInput{RouteTableId: &pubID, SubnetId: &public})
	if err != nil || pubAssoc.AssociationState.State != types.RouteTableAssociationStateCodeAssociated {
		t.Fatalf("associate = %+v, %v", pubAssoc, err)
	}
	priv, _ := c.CreateRouteTable(ctx, &sdkec2.CreateRouteTableInput{VpcId: &vpc})
	privID := *priv.RouteTable.RouteTableId
	if _, err := c.CreateRoute(ctx, &sdkec2.CreateRouteInput{RouteTableId: &privID, DestinationCidrBlock: sdkaws.String("0.0.0.0/0"), NatGatewayId: &natID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AssociateRouteTable(ctx, &sdkec2.AssociateRouteTableInput{RouteTableId: &privID, SubnetId: &public}); code(err) != "Resource.AlreadyAssociated" {
		t.Errorf("second association of a subnet: %v", err)
	}
	privAssoc, err := c.AssociateRouteTable(ctx, &sdkec2.AssociateRouteTableInput{RouteTableId: &privID, SubnetId: &private})
	if err != nil {
		t.Fatal(err)
	}

	byAssoc, err := c.DescribeRouteTables(ctx, &sdkec2.DescribeRouteTablesInput{Filters: []types.Filter{filter("association.route-table-association-id", *privAssoc.AssociationId)}})
	if err != nil || len(byAssoc.RouteTables) != 1 {
		t.Fatalf("by association = %+v, %v", byAssoc, err)
	}
	rt := byAssoc.RouteTables[0]
	if len(rt.Routes) != 2 || *rt.Routes[0].GatewayId != "local" || *rt.Routes[1].NatGatewayId != natID || rt.Routes[1].State != types.RouteStateActive ||
		*rt.Associations[0].SubnetId != private {
		t.Errorf("private table = %+v", rt)
	}
	bySubnet, _ := c.DescribeRouteTables(ctx, &sdkec2.DescribeRouteTablesInput{Filters: []types.Filter{filter("association.subnet-id", public)}})
	if len(bySubnet.RouteTables) != 1 || *bySubnet.RouteTables[0].RouteTableId != pubID {
		t.Errorf("by subnet = %+v", bySubnet)
	}
	inVPC, _ := c.DescribeRouteTables(ctx, &sdkec2.DescribeRouteTablesInput{Filters: []types.Filter{filter("vpc-id", vpc)}})
	if len(inVPC.RouteTables) != 3 {
		t.Errorf("%d tables in the VPC, want main + 2", len(inVPC.RouteTables))
	}
	if _, err := c.ReplaceRoute(ctx, &sdkec2.ReplaceRouteInput{RouteTableId: &privID, DestinationCidrBlock: sdkaws.String("0.0.0.0/0"), GatewayId: &igwID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ReplaceRoute(ctx, &sdkec2.ReplaceRouteInput{RouteTableId: &privID, DestinationCidrBlock: sdkaws.String("0.0.0.0/0"), NatGatewayId: &natID}); err != nil {
		t.Fatal(err)
	}

	// Destroy, in dependency order.
	if _, err := c.DeleteSubnet(ctx, &sdkec2.DeleteSubnetInput{SubnetId: &public}); code(err) != "DependencyViolation" {
		t.Errorf("delete subnet with a NAT gateway: %v", err)
	}
	if _, err := c.DeleteInternetGateway(ctx, &sdkec2.DeleteInternetGatewayInput{InternetGatewayId: &igwID}); code(err) != "DependencyViolation" {
		t.Errorf("delete attached gateway: %v", err)
	}
	for _, a := range []*string{pubAssoc.AssociationId, privAssoc.AssociationId} {
		if _, err := c.DisassociateRouteTable(ctx, &sdkec2.DisassociateRouteTableInput{AssociationId: a}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.DeleteRoute(ctx, &sdkec2.DeleteRouteInput{RouteTableId: &privID, DestinationCidrBlock: sdkaws.String("0.0.0.0/0")}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{pubID, privID} {
		if _, err := c.DeleteRouteTable(ctx, &sdkec2.DeleteRouteTableInput{RouteTableId: sdkaws.String(id)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.DescribeRouteTables(ctx, &sdkec2.DescribeRouteTablesInput{RouteTableIds: []string{pubID}}); code(err) != "InvalidRouteTableID.NotFound" {
		t.Errorf("deleted table: %v", err)
	}
	if _, err := c.DeleteNatGateway(ctx, &sdkec2.DeleteNatGatewayInput{NatGatewayId: &natID}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DescribeNatGateways(ctx, &sdkec2.DescribeNatGatewaysInput{NatGatewayIds: []string{natID}}); code(err) != "NatGatewayNotFound" {
		t.Errorf("deleted NAT gateway: %v", err)
	}
	// What the AWS provider does before releasing an address it saw
	// associated: the association went with the gateway.
	if _, err := c.DisassociateAddress(ctx, &sdkec2.DisassociateAddressInput{AssociationId: assoc}); code(err) != "InvalidAssociationID.NotFound" {
		t.Errorf("disassociate after the gateway: %v", err)
	}
	if _, err := c.ReleaseAddress(ctx, &sdkec2.ReleaseAddressInput{AllocationId: eip.AllocationId}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DescribeAddresses(ctx, &sdkec2.DescribeAddressesInput{AllocationIds: []string{*eip.AllocationId}}); code(err) != "InvalidAllocationID.NotFound" {
		t.Errorf("released address: %v", err)
	}
	if _, err := c.DeleteVpc(ctx, &sdkec2.DeleteVpcInput{VpcId: &vpc}); code(err) != "DependencyViolation" {
		t.Errorf("delete VPC with subnets and gateway: %v", err)
	}
	if _, err := c.DetachInternetGateway(ctx, &sdkec2.DetachInternetGatewayInput{InternetGatewayId: &igwID, VpcId: &vpc}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeleteInternetGateway(ctx, &sdkec2.DeleteInternetGatewayInput{InternetGatewayId: &igwID}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{public, private} {
		if _, err := c.DeleteSubnet(ctx, &sdkec2.DeleteSubnetInput{SubnetId: sdkaws.String(s)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.DeleteVpc(ctx, &sdkec2.DeleteVpcInput{VpcId: &vpc}); err != nil {
		t.Errorf("delete VPC: %v", err)
	}
}

// Terraform associates subnets in parallel: none may be lost.
func TestConcurrentAssociations(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	vpc := newVPC(t, c, "10.0.0.0/16")
	rt, err := c.CreateRouteTable(ctx, &sdkec2.CreateRouteTableInput{VpcId: &vpc})
	if err != nil {
		t.Fatal(err)
	}
	var subnets []string
	for i := range 8 {
		subnets = append(subnets, newSubnet(t, c, vpc, fmt.Sprintf("10.0.%d.0/24", i)))
	}
	var wg sync.WaitGroup
	for _, sub := range subnets {
		wg.Go(func() {
			if _, err := c.AssociateRouteTable(ctx, &sdkec2.AssociateRouteTableInput{RouteTableId: rt.RouteTable.RouteTableId, SubnetId: &sub}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	out, err := c.DescribeRouteTables(ctx, &sdkec2.DescribeRouteTablesInput{RouteTableIds: []string{*rt.RouteTable.RouteTableId}})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(out.RouteTables[0].Associations); n != len(subnets) {
		t.Errorf("%d associations, want %d", n, len(subnets))
	}
}

// TestDefaultSecurityGroup follows what aws_default_security_group does:
// it takes over the group every VPC has, tags it and replaces its rules.
func TestDefaultSecurityGroup(t *testing.T) {
	c, st := setup(t)
	ctx := context.Background()
	vpc := newVPC(t, c, "10.0.0.0/16")
	other := newVPC(t, c, "10.1.0.0/16")
	find := func(vpc string) types.SecurityGroup {
		t.Helper()
		out, err := c.DescribeSecurityGroups(ctx, &sdkec2.DescribeSecurityGroupsInput{
			Filters: []types.Filter{filter("vpc-id", vpc), filter("group-name", "default")}})
		if err != nil || len(out.SecurityGroups) != 1 {
			t.Fatalf("default group of %s: %+v %v", vpc, out, err)
		}
		return out.SecurityGroups[0]
	}
	g := find(vpc)
	name := []types.Tag{{Key: sdkaws.String("Name"), Value: sdkaws.String("closed")}}
	if _, err := c.CreateTags(ctx, &sdkec2.CreateTagsInput{Resources: []string{*g.GroupId}, Tags: name}); err != nil {
		t.Fatal(err)
	}
	tagged := find(vpc)
	if *tagged.GroupId != *g.GroupId || len(tagged.Tags) != 1 || len(tagged.IpPermissions) != 1 || len(tagged.IpPermissionsEgress) != 1 {
		t.Errorf("tagging changed more than the tags: %+v", tagged)
	}
	if _, err := c.RevokeSecurityGroupIngress(ctx, &sdkec2.RevokeSecurityGroupIngressInput{GroupId: g.GroupId, IpPermissions: g.IpPermissions}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RevokeSecurityGroupEgress(ctx, &sdkec2.RevokeSecurityGroupEgressInput{GroupId: g.GroupId, IpPermissions: g.IpPermissionsEgress}); err != nil {
		t.Fatal(err)
	}
	if closed := find(vpc); len(closed.Tags) != 1 || len(closed.IpPermissions)+len(closed.IpPermissionsEgress) != 0 {
		t.Errorf("rules left: %+v", closed)
	}
	// The other VPC's is untouched, and its rules can be tagged too.
	if o := find(other); len(o.Tags) != 0 || len(o.IpPermissions) != 1 {
		t.Errorf("the other VPC's group changed: %+v", o)
	}
	rules, err := c.DescribeSecurityGroupRules(ctx, &sdkec2.DescribeSecurityGroupRulesInput{Filters: []types.Filter{filter("group-id", *find(other).GroupId)}})
	if err != nil || len(rules.SecurityGroupRules) != 2 {
		t.Fatalf("rules = %+v %v", rules, err)
	}
	if _, err := c.CreateTags(ctx, &sdkec2.CreateTagsInput{Resources: []string{*rules.SecurityGroupRules[0].SecurityGroupRuleId}, Tags: name}); err != nil {
		t.Error(err)
	}

	if _, err := c.DeleteSecurityGroup(ctx, &sdkec2.DeleteSecurityGroupInput{GroupId: g.GroupId}); code(err) != "CannotDelete" {
		t.Errorf("deleting a default group: %v", err)
	}
	// It goes with its VPC, which it does not hold back.
	if _, err := c.DeleteVpc(ctx, &sdkec2.DeleteVpcInput{VpcId: &vpc}); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.List("ec2-security-group"); len(left) != 1 {
		t.Errorf("groups left: %+v", left)
	}
}
