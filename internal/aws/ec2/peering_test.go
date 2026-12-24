package ec2_test

import (
	"context"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ec2/types"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
)

// TestPeering follows aws_vpc_peering_connection with auto_accept.
func TestPeering(t *testing.T) {
	c, st := setup(t)
	ctx := context.Background()
	tools, dev := newVPC(t, c, "10.30.0.0/16"), newVPC(t, c, "10.10.0.0/16")
	out, err := c.CreateVpcPeeringConnection(ctx, &sdkec2.CreateVpcPeeringConnectionInput{VpcId: &tools, PeerVpcId: &dev,
		TagSpecifications: []types.TagSpecification{{ResourceType: types.ResourceTypeVpcPeeringConnection,
			Tags: []types.Tag{{Key: sdkaws.String("Name"), Value: sdkaws.String("tools-to-dev")}}}}})
	if err != nil {
		t.Fatal(err)
	}
	pcx := *out.VpcPeeringConnection.VpcPeeringConnectionId
	if out.VpcPeeringConnection.Status.Code != types.VpcPeeringConnectionStateReasonCodePendingAcceptance ||
		*out.VpcPeeringConnection.AccepterVpcInfo.CidrBlock != "10.10.0.0/16" {
		t.Errorf("created %+v", out.VpcPeeringConnection)
	}
	if _, err := c.CreateVpcPeeringConnection(ctx, &sdkec2.CreateVpcPeeringConnectionInput{VpcId: &tools, PeerVpcId: sdkaws.String("vpc-0nope")}); code(err) != "InvalidVpcID.NotFound" {
		t.Errorf("missing peer: %v", err)
	}
	if _, err := c.CreateVpcPeeringConnection(ctx, &sdkec2.CreateVpcPeeringConnectionInput{VpcId: &tools, PeerVpcId: &dev, PeerOwnerId: sdkaws.String("210987654321")}); code(err) != "InvalidParameterValue" {
		t.Errorf("another account: %v", err)
	}
	if _, err := c.ModifyVpcPeeringConnectionOptions(ctx, &sdkec2.ModifyVpcPeeringConnectionOptionsInput{VpcPeeringConnectionId: &pcx,
		RequesterPeeringConnectionOptions: &types.PeeringConnectionOptionsRequest{AllowDnsResolutionFromRemoteVpc: sdkaws.Bool(true)}}); code(err) != "OperationNotPermitted" {
		t.Errorf("options before acceptance: %v", err)
	}
	acc, err := c.AcceptVpcPeeringConnection(ctx, &sdkec2.AcceptVpcPeeringConnectionInput{VpcPeeringConnectionId: &pcx})
	if err != nil || acc.VpcPeeringConnection.Status.Code != types.VpcPeeringConnectionStateReasonCodeActive {
		t.Fatalf("accept: %+v %v", acc, err)
	}
	if _, err := c.AcceptVpcPeeringConnection(ctx, &sdkec2.AcceptVpcPeeringConnectionInput{VpcPeeringConnectionId: &pcx}); code(err) != "InvalidStateTransition" {
		t.Errorf("second accept: %v", err)
	}
	mod, err := c.ModifyVpcPeeringConnectionOptions(ctx, &sdkec2.ModifyVpcPeeringConnectionOptionsInput{VpcPeeringConnectionId: &pcx,
		AccepterPeeringConnectionOptions: &types.PeeringConnectionOptionsRequest{AllowDnsResolutionFromRemoteVpc: sdkaws.Bool(true)}})
	if err != nil || !*mod.AccepterPeeringConnectionOptions.AllowDnsResolutionFromRemoteVpc {
		t.Errorf("modify: %+v %v", mod, err)
	}
	desc, err := c.DescribeVpcPeeringConnections(ctx, &sdkec2.DescribeVpcPeeringConnectionsInput{
		Filters: []types.Filter{filter("requester-vpc-info.vpc-id", tools), filter("status-code", "active"), filter("tag:Name", "tools-to-dev")}})
	if err != nil || len(desc.VpcPeeringConnections) != 1 {
		t.Fatalf("describe: %+v %v", desc, err)
	}
	if p := desc.VpcPeeringConnections[0]; !*p.AccepterVpcInfo.PeeringOptions.AllowDnsResolutionFromRemoteVpc || *p.RequesterVpcInfo.PeeringOptions.AllowDnsResolutionFromRemoteVpc {
		t.Errorf("options = %+v / %+v", p.RequesterVpcInfo.PeeringOptions, p.AccepterVpcInfo.PeeringOptions)
	}

	// A route through the peering.
	rt, err := c.CreateRouteTable(ctx, &sdkec2.CreateRouteTableInput{VpcId: &tools})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateRoute(ctx, &sdkec2.CreateRouteInput{RouteTableId: rt.RouteTable.RouteTableId,
		DestinationCidrBlock: sdkaws.String("10.10.0.0/16"), VpcPeeringConnectionId: &pcx}); err != nil {
		t.Errorf("route via peering: %v", err)
	}

	if _, err := c.DeleteVpcPeeringConnection(ctx, &sdkec2.DeleteVpcPeeringConnectionInput{VpcPeeringConnectionId: &pcx}); err != nil {
		t.Fatal(err)
	}
	desc, err = c.DescribeVpcPeeringConnections(ctx, &sdkec2.DescribeVpcPeeringConnectionsInput{VpcPeeringConnectionIds: []string{pcx}})
	if err != nil || desc.VpcPeeringConnections[0].Status.Code != types.VpcPeeringConnectionStateReasonCodeDeleting {
		t.Errorf("after delete: %+v %v", desc, err)
	}
	tables, err := c.DescribeRouteTables(ctx, &sdkec2.DescribeRouteTablesInput{RouteTableIds: []string{*rt.RouteTable.RouteTableId}})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range tables.RouteTables[0].Routes {
		if r.VpcPeeringConnectionId != nil && r.State != types.RouteStateBlackhole {
			t.Errorf("route through the deleted peering is %s", r.State)
		}
	}
	// The reconciler detaches and removes it.
	st.Remove(model.KindVPCPeering, pcx)
	if _, err := c.DescribeVpcPeeringConnections(ctx, &sdkec2.DescribeVpcPeeringConnectionsInput{VpcPeeringConnectionIds: []string{pcx}}); code(err) != "InvalidVpcPeeringConnectionID.NotFound" {
		t.Errorf("removed: %v", err)
	}
}
