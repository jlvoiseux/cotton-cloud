package ec2_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/ec2"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func setup(t *testing.T) (*sdkec2.Client, *store.Store) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	f := aws.NewFacade()
	f.AddQuery(ec2.New(id, st))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return sdkec2.NewFromConfig(awstest.Config(t, srv)), st
}

func code(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func TestVPCLifecycle(t *testing.T) {
	c, st := setup(t)
	ctx := context.Background()
	created, err := c.CreateVpc(ctx, &sdkec2.CreateVpcInput{
		CidrBlock: sdkaws.String("10.0.0.0/16"),
		TagSpecifications: []types.TagSpecification{{
			ResourceType: types.ResourceTypeVpc,
			Tags:         []types.Tag{{Key: sdkaws.String("Name"), Value: sdkaws.String("dev")}},
		}},
	})
	if err != nil {
		t.Fatalf("CreateVpc: %v", err)
	}
	vpcID := *created.Vpc.VpcId
	if created.Vpc.State != types.VpcStatePending {
		t.Errorf("new VPC state = %s, want pending until the network exists", created.Vpc.State)
	}
	// Desired state recorded, actual state pending: the reconciler converges.
	o, _ := st.Get(model.KindVPC, vpcID)
	st.UpdateStatus(model.KindVPC, vpcID, store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: o.Generation})

	out, err := c.DescribeVpcs(ctx, &sdkec2.DescribeVpcsInput{Filters: []types.Filter{{Name: sdkaws.String("tag:Name"), Values: []string{"dev"}}}})
	if err != nil || len(out.Vpcs) != 1 || out.Vpcs[0].State != types.VpcStateAvailable || *out.Vpcs[0].CidrBlock != "10.0.0.0/16" {
		t.Fatalf("DescribeVpcs = %+v, %v", out, err)
	}

	if _, err := c.ModifyVpcAttribute(ctx, &sdkec2.ModifyVpcAttributeInput{VpcId: &vpcID, EnableDnsHostnames: &types.AttributeBooleanValue{Value: sdkaws.Bool(true)}}); err != nil {
		t.Fatal(err)
	}
	attr, err := c.DescribeVpcAttribute(ctx, &sdkec2.DescribeVpcAttributeInput{VpcId: &vpcID, Attribute: types.VpcAttributeNameEnableDnsHostnames})
	if err != nil || !*attr.EnableDnsHostnames.Value {
		t.Errorf("enableDnsHostnames = %+v, %v", attr, err)
	}

	// The provider's follow-up reads.
	rts, err := c.DescribeRouteTables(ctx, &sdkec2.DescribeRouteTablesInput{Filters: []types.Filter{
		{Name: sdkaws.String("association.main"), Values: []string{"true"}},
		{Name: sdkaws.String("vpc-id"), Values: []string{vpcID}},
	}})
	if err != nil || len(rts.RouteTables) != 1 {
		t.Errorf("main route table: %+v, %v", rts, err)
	}
	sgs, err := c.DescribeSecurityGroups(ctx, &sdkec2.DescribeSecurityGroupsInput{Filters: []types.Filter{
		{Name: sdkaws.String("group-name"), Values: []string{"default"}},
		{Name: sdkaws.String("vpc-id"), Values: []string{vpcID}},
	}})
	if err != nil || len(sgs.SecurityGroups) != 1 {
		t.Errorf("default security group: %+v, %v", sgs, err)
	}
	acls, err := c.DescribeNetworkAcls(ctx, &sdkec2.DescribeNetworkAclsInput{Filters: []types.Filter{
		{Name: sdkaws.String("default"), Values: []string{"true"}},
		{Name: sdkaws.String("vpc-id"), Values: []string{vpcID}},
	}})
	if err != nil || len(acls.NetworkAcls) != 1 {
		t.Errorf("default network ACL: %+v, %v", acls, err)
	}

	sub, err := c.CreateSubnet(ctx, &sdkec2.CreateSubnetInput{VpcId: &vpcID, CidrBlock: sdkaws.String("10.0.1.0/24"), AvailabilityZone: sdkaws.String("us-east-1b")})
	if err != nil {
		t.Fatalf("CreateSubnet: %v", err)
	}
	if *sub.Subnet.AvailableIpAddressCount != 251 || *sub.Subnet.AvailabilityZoneId != "use1-az2" {
		t.Errorf("subnet = %+v", sub.Subnet)
	}
	if _, err := c.CreateSubnet(ctx, &sdkec2.CreateSubnetInput{VpcId: &vpcID, CidrBlock: sdkaws.String("10.0.1.128/25")}); code(err) != "InvalidSubnet.Conflict" {
		t.Errorf("overlapping subnet: %v", err)
	}
	if _, err := c.CreateSubnet(ctx, &sdkec2.CreateSubnetInput{VpcId: &vpcID, CidrBlock: sdkaws.String("192.168.0.0/24")}); code(err) != "InvalidSubnet.Range" {
		t.Errorf("subnet outside VPC: %v", err)
	}

	if _, err := c.DeleteVpc(ctx, &sdkec2.DeleteVpcInput{VpcId: &vpcID}); code(err) != "DependencyViolation" {
		t.Errorf("DeleteVpc with subnets: %v", err)
	}
	if _, err := c.DeleteSubnet(ctx, &sdkec2.DeleteSubnetInput{SubnetId: sub.Subnet.SubnetId}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeleteVpc(ctx, &sdkec2.DeleteVpcInput{VpcId: &vpcID}); err != nil {
		t.Fatal(err)
	}
	// Deletion is asynchronous: the reconciler removes the network, but the
	// VPC is gone for the API at once, as on AWS.
	if o, _ := st.Get(model.KindVPC, vpcID); o == nil || !o.Deleting {
		t.Errorf("VPC not marked for deletion: %+v", o)
	}
	if _, err := c.DescribeVpcs(ctx, &sdkec2.DescribeVpcsInput{VpcIds: []string{vpcID}}); code(err) != "InvalidVpcID.NotFound" {
		t.Errorf("DescribeVpcs after delete: %v", err)
	}
	// An id asked for that does not exist is NotFound, filters or not.
	if _, err := c.DescribeVpcs(ctx, &sdkec2.DescribeVpcsInput{VpcIds: []string{vpcID},
		Filters: []types.Filter{{Name: sdkaws.String("state"), Values: []string{"available"}}}}); code(err) != "InvalidVpcID.NotFound" {
		t.Errorf("DescribeVpcs with filters after delete: %v", err)
	}
}

func TestTagsAndZones(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	vpc, _ := c.CreateVpc(ctx, &sdkec2.CreateVpcInput{CidrBlock: sdkaws.String("10.1.0.0/16")})
	id := *vpc.Vpc.VpcId
	c.CreateTags(ctx, &sdkec2.CreateTagsInput{Resources: []string{id}, Tags: []types.Tag{{Key: sdkaws.String("a"), Value: sdkaws.String("1")}, {Key: sdkaws.String("b"), Value: sdkaws.String("2")}}})
	c.DeleteTags(ctx, &sdkec2.DeleteTagsInput{Resources: []string{id}, Tags: []types.Tag{{Key: sdkaws.String("a")}}})
	out, _ := c.DescribeVpcs(ctx, &sdkec2.DescribeVpcsInput{VpcIds: []string{id}})
	if tags := out.Vpcs[0].Tags; len(tags) != 1 || *tags[0].Key != "b" {
		t.Errorf("tags = %+v", tags)
	}

	zones, err := c.DescribeAvailabilityZones(ctx, &sdkec2.DescribeAvailabilityZonesInput{Filters: []types.Filter{{Name: sdkaws.String("state"), Values: []string{"available"}}}})
	if err != nil || len(zones.AvailabilityZones) != 3 || *zones.AvailabilityZones[0].ZoneName != "us-east-1a" {
		t.Fatalf("zones = %+v, %v", zones, err)
	}
	sn, err := c.CreateSubnet(ctx, &sdkec2.CreateSubnetInput{VpcId: &id, CidrBlock: sdkaws.String("10.1.1.0/24"), AvailabilityZoneId: zones.AvailabilityZones[1].ZoneId})
	if err != nil || *sn.Subnet.AvailabilityZone != "us-east-1b" {
		t.Errorf("subnet by zone id = %+v, %v", sn, err)
	}
}

func TestUnsupportedFilterIsRejected(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	c.CreateVpc(ctx, &sdkec2.CreateVpcInput{CidrBlock: sdkaws.String("10.1.0.0/16")})
	_, err := c.DescribeVpcs(ctx, &sdkec2.DescribeVpcsInput{Filters: []types.Filter{{Name: sdkaws.String("ipv6-cidr-block-association.ipv6-pool"), Values: []string{"x"}}}})
	if err == nil {
		t.Error("unsupported filter accepted")
	}
}
