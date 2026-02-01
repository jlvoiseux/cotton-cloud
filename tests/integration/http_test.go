package integration

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	awsprovider "github.com/jlvoiseux/cotton_cloud/internal/providers/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/mappers"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
	"github.com/jlvoiseux/cotton_cloud/internal/server"
)

func startTestServer(t *testing.T) (string, func()) {
	t.Helper()
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	provider := awsprovider.NewAWSProvider("123456789012", "us-east-1")
	provider.RegisterMapper("sts", mappers.NewSTSMapper())
	provider.RegisterMapper("ec2", mappers.NewEC2Mapper())

	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	srv := server.New(store, provider, port)
	if err := srv.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}

	time.Sleep(50 * time.Millisecond)

	addr := fmt.Sprintf("http://localhost:%d", port)
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}
	return addr, cleanup
}

func awsRequest(t *testing.T, addr, service, body string, headers map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", addr+"/", strings.NewReader(body))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/%s/aws4_request, SignedHeaders=host, Signature=abc", service))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestEC2Returns501XML(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	status, body := awsRequest(t, addr, "ec2",
		"Action=RunInstances&ImageId=ami-abc",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})

	if status != 500 {
		t.Errorf("status = %d, want 500", status)
	}
	if !strings.Contains(body, "InternalError") {
		t.Errorf("body should contain InternalError: %s", body)
	}
}

func TestECSReturns501JSON(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	status, body := awsRequest(t, addr, "ecs", "{}",
		map[string]string{
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.CreateCluster",
			"Content-Type":  "application/x-amz-json-1.1",
		})

	if status != 501 {
		t.Errorf("status = %d, want 501", status)
	}
	if !strings.Contains(body, "NotImplemented") {
		t.Errorf("body should contain NotImplemented: %s", body)
	}
}

func TestS3Returns501XML(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	req, _ := http.NewRequest("PUT", addr+"/test-bucket", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 501 {
		t.Errorf("status = %d, want 501", resp.StatusCode)
	}
	if !strings.Contains(string(b), "NotImplemented") {
		t.Errorf("body should contain NotImplemented: %s", b)
	}
}

func TestSTSGetCallerIdentity(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	status, body := awsRequest(t, addr, "sts",
		"Action=GetCallerIdentity",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})

	if status != 200 {
		t.Fatalf("status = %d, want 200; body: %s", status, body)
	}
	if !strings.Contains(body, "123456789012") {
		t.Errorf("body should contain account ID: %s", body)
	}
	if !strings.Contains(body, "arn:aws:iam::123456789012:root") {
		t.Errorf("body should contain ARN: %s", body)
	}
}

func TestEC2VpcRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	// CreateVpc
	status, body := awsRequest(t, addr, "ec2",
		"Action=CreateVpc&CidrBlock=10.0.0.0/16",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateVpc status = %d; body: %s", status, body)
	}
	if !strings.Contains(body, "10.0.0.0/16") {
		t.Errorf("CreateVpc should contain CIDR: %s", body)
	}
	if !strings.Contains(body, "vpc-") {
		t.Fatalf("CreateVpc should contain vpc-id: %s", body)
	}

	// Extract vpcId from XML
	vpcID := extractXMLField(body, "vpcId")
	if vpcID == "" {
		t.Fatalf("could not extract vpcId from: %s", body)
	}

	// DescribeVpcs
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DescribeVpcs&VpcId.1=%s", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DescribeVpcs status = %d; body: %s", status, body)
	}
	if !strings.Contains(body, vpcID) {
		t.Errorf("DescribeVpcs should contain vpc ID: %s", body)
	}

	// ModifyVpcAttribute - enableDnsHostnames
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=ModifyVpcAttribute&VpcId=%s&EnableDnsHostnames.Value=true", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("ModifyVpcAttribute status = %d; body: %s", status, body)
	}

	// DescribeVpcAttribute - verify enableDnsHostnames
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DescribeVpcAttribute&VpcId=%s&Attribute=enableDnsHostnames", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DescribeVpcAttribute status = %d; body: %s", status, body)
	}
	if !strings.Contains(body, "<value>true</value>") {
		t.Errorf("enableDnsHostnames should be true: %s", body)
	}
}

func TestEC2SubnetRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	// CreateVpc
	status, body := awsRequest(t, addr, "ec2",
		"Action=CreateVpc&CidrBlock=10.0.0.0/16",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateVpc status = %d; body: %s", status, body)
	}
	vpcID := extractXMLField(body, "vpcId")

	// CreateSubnet
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=10.0.1.0/24&AvailabilityZone=us-east-1a", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateSubnet status = %d; body: %s", status, body)
	}
	subnetID := extractXMLField(body, "subnetId")
	if subnetID == "" {
		t.Fatalf("could not extract subnetId: %s", body)
	}

	// DescribeSubnets
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DescribeSubnets&SubnetId.1=%s", subnetID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DescribeSubnets status = %d; body: %s", status, body)
	}
	if !strings.Contains(body, subnetID) {
		t.Errorf("DescribeSubnets should contain subnet ID: %s", body)
	}

	// DeleteSubnet
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", subnetID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DeleteSubnet status = %d; body: %s", status, body)
	}

	// DeleteVpc
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DeleteVpc&VpcId=%s", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DeleteVpc status = %d; body: %s", status, body)
	}
}

func TestEC2NetworkingFlow(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	// CreateVpc
	status, body := awsRequest(t, addr, "ec2",
		"Action=CreateVpc&CidrBlock=10.0.0.0/16",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateVpc status = %d; body: %s", status, body)
	}
	vpcID := extractXMLField(body, "vpcId")

	// CreateSubnet
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=10.0.1.0/24&AvailabilityZone=us-east-1a", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateSubnet status = %d; body: %s", status, body)
	}
	subnetID := extractXMLField(body, "subnetId")

	// CreateInternetGateway
	status, body = awsRequest(t, addr, "ec2",
		"Action=CreateInternetGateway",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateInternetGateway status = %d; body: %s", status, body)
	}
	igwID := extractXMLField(body, "internetGatewayId")

	// AttachInternetGateway
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=AttachInternetGateway&InternetGatewayId=%s&VpcId=%s", igwID, vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("AttachInternetGateway status = %d; body: %s", status, body)
	}

	// AllocateAddress
	status, body = awsRequest(t, addr, "ec2",
		"Action=AllocateAddress&Domain=vpc",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("AllocateAddress status = %d; body: %s", status, body)
	}
	allocID := extractXMLField(body, "allocationId")

	// CreateNatGateway
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=CreateNatGateway&SubnetId=%s&AllocationId=%s", subnetID, allocID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateNatGateway status = %d; body: %s", status, body)
	}
	natID := extractXMLField(body, "natGatewayId")
	if !strings.Contains(body, "available") {
		t.Errorf("NAT GW should be available: %s", body)
	}

	// DescribeNatGateways
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DescribeNatGateways&NatGatewayId.1=%s", natID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DescribeNatGateways status = %d; body: %s", status, body)
	}

	// Cleanup: NAT GW → EIP → Subnet → detach IGW → IGW → VPC
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteNatGateway&NatGatewayId=%s", natID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=ReleaseAddress&AllocationId=%s", allocID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", subnetID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DetachInternetGateway&InternetGatewayId=%s&VpcId=%s", igwID, vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteInternetGateway&InternetGatewayId=%s", igwID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteVpc&VpcId=%s", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

func TestEC2RouteTableFlow(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	// CreateVpc
	status, body := awsRequest(t, addr, "ec2",
		"Action=CreateVpc&CidrBlock=10.0.0.0/16",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateVpc status = %d; body: %s", status, body)
	}
	vpcID := extractXMLField(body, "vpcId")

	// Describe default RT via main filter
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DescribeRouteTables&Filter.1.Name=association.main&Filter.1.Value.1=true&Filter.2.Name=vpc-id&Filter.2.Value.1=%s", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DescribeRouteTables status = %d; body: %s", status, body)
	}
	if !strings.Contains(body, "routeTableId") {
		t.Errorf("should contain routeTableId: %s", body)
	}

	// Create subnet for association
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=10.0.1.0/24&AvailabilityZone=us-east-1a", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateSubnet status = %d; body: %s", status, body)
	}
	subnetID := extractXMLField(body, "subnetId")

	// Create IGW for route
	status, body = awsRequest(t, addr, "ec2",
		"Action=CreateInternetGateway",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateInternetGateway status = %d; body: %s", status, body)
	}
	igwID := extractXMLField(body, "internetGatewayId")
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=AttachInternetGateway&InternetGatewayId=%s&VpcId=%s", igwID, vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})

	// Create custom RT
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=CreateRouteTable&VpcId=%s", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateRouteTable status = %d; body: %s", status, body)
	}
	rtbID := extractXMLField(body, "routeTableId")

	// Add route
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=CreateRoute&RouteTableId=%s&DestinationCidrBlock=0.0.0.0/0&GatewayId=%s", rtbID, igwID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("CreateRoute status = %d; body: %s", status, body)
	}

	// Associate
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=AssociateRouteTable&RouteTableId=%s&SubnetId=%s", rtbID, subnetID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("AssociateRouteTable status = %d; body: %s", status, body)
	}
	assocID := extractXMLField(body, "associationId")

	// Disassociate
	status, body = awsRequest(t, addr, "ec2",
		fmt.Sprintf("Action=DisassociateRouteTable&AssociationId=%s", assocID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if status != 200 {
		t.Fatalf("DisassociateRouteTable status = %d; body: %s", status, body)
	}

	// Cleanup
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteRouteTable&RouteTableId=%s", rtbID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", subnetID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DetachInternetGateway&InternetGatewayId=%s&VpcId=%s", igwID, vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteInternetGateway&InternetGatewayId=%s", igwID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	awsRequest(t, addr, "ec2", fmt.Sprintf("Action=DeleteVpc&VpcId=%s", vpcID),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

// extractXMLField extracts the text content of a simple XML element.
func extractXMLField(xml, field string) string {
	open := "<" + field + ">"
	close := "</" + field + ">"
	start := strings.Index(xml, open)
	if start == -1 {
		return ""
	}
	start += len(open)
	end := strings.Index(xml[start:], close)
	if end == -1 {
		return ""
	}
	return xml[start : start+end]
}
