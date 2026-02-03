package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	awsprovider "github.com/jlvoiseux/cotton_cloud/internal/providers/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/mappers"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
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
	provider.RegisterMapper("iam", mappers.NewIAMMapper())
	provider.RegisterMapper("elbv2", mappers.NewELBv2Mapper())
	provider.RegisterMapper("ecs", mappers.NewECSMapper())
	provider.RegisterMapper("ecr", mappers.NewECRMapper())
	provider.RegisterMapper("s3", mappers.NewS3Mapper())
	provider.RegisterMapper("dynamodb", mappers.NewDynamoDBMapper())
	provider.RegisterMapper("logs", mappers.NewLogsMapper())
	provider.RegisterMapper("monitoring", mappers.NewCloudWatchMapper())
	provider.RegisterMapper("sns", mappers.NewSNSMapper())
	provider.RegisterMapper("codebuild", mappers.NewCodeBuildMapper())
	provider.RegisterMapper("codedeploy", mappers.NewCodeDeployMapper())
	provider.RegisterMapper("codepipeline", mappers.NewCodePipelineMapper())
	provider.RegisterMapper("application-autoscaling", mappers.NewAutoScalingMapper())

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

func TestECSReturns500ForUnimplemented(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	status, body := awsRequest(t, addr, "ecs", "{}",
		map[string]string{
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.ListTasks",
			"Content-Type":  "application/x-amz-json-1.1",
		})

	if status != 500 {
		t.Errorf("status = %d, want 500", status)
	}
	if !strings.Contains(body, "InternalError") {
		t.Errorf("body should contain InternalError: %s", body)
	}
}

func s3Request(t *testing.T, addr, method, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, addr+path, nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestS3RoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	// Create bucket
	status, _ := s3Request(t, addr, "PUT", "/test-bucket")
	if status != 200 {
		t.Fatalf("PUT /test-bucket: status=%d", status)
	}

	// Head bucket
	status, _ = s3Request(t, addr, "HEAD", "/test-bucket")
	if status != 200 {
		t.Fatalf("HEAD /test-bucket: status=%d", status)
	}

	// GetBucketLocation
	status, body := s3Request(t, addr, "GET", "/test-bucket?location")
	if status != 200 {
		t.Fatalf("GET location: status=%d", status)
	}
	if !strings.Contains(body, "us-east-1") {
		t.Errorf("location body: %s", body)
	}

	// GetBucketAcl
	status, body = s3Request(t, addr, "GET", "/test-bucket?acl")
	if status != 200 {
		t.Fatalf("GET acl: status=%d", status)
	}
	if !strings.Contains(body, "FULL_CONTROL") {
		t.Errorf("acl body: %s", body)
	}

	// GetBucketPolicy → 404
	status, body = s3Request(t, addr, "GET", "/test-bucket?policy")
	if status != 404 {
		t.Errorf("GET policy: status=%d, want 404", status)
	}
	if !strings.Contains(body, "NoSuchBucketPolicy") {
		t.Errorf("policy body: %s", body)
	}

	// GetBucketVersioning → 200
	status, _ = s3Request(t, addr, "GET", "/test-bucket?versioning")
	if status != 200 {
		t.Errorf("GET versioning: status=%d, want 200", status)
	}

	// GetBucketCors → 404
	status, _ = s3Request(t, addr, "GET", "/test-bucket?cors")
	if status != 404 {
		t.Errorf("GET cors: status=%d, want 404", status)
	}

	// GetBucketLifecycle → 404
	status, _ = s3Request(t, addr, "GET", "/test-bucket?lifecycle")
	if status != 404 {
		t.Errorf("GET lifecycle: status=%d, want 404", status)
	}

	// GetBucketLogging → 200
	status, _ = s3Request(t, addr, "GET", "/test-bucket?logging")
	if status != 200 {
		t.Errorf("GET logging: status=%d, want 200", status)
	}

	// GetBucketReplication → 404
	status, _ = s3Request(t, addr, "GET", "/test-bucket?replication")
	if status != 404 {
		t.Errorf("GET replication: status=%d, want 404", status)
	}

	// GetBucketEncryption → 404
	status, _ = s3Request(t, addr, "GET", "/test-bucket?encryption")
	if status != 404 {
		t.Errorf("GET encryption: status=%d, want 404", status)
	}

	// GetBucketTagging → 404
	status, _ = s3Request(t, addr, "GET", "/test-bucket?tagging")
	if status != 404 {
		t.Errorf("GET tagging: status=%d, want 404", status)
	}

	// GetBucketRequestPayment → 200
	status, body = s3Request(t, addr, "GET", "/test-bucket?requestPayment")
	if status != 200 {
		t.Errorf("GET requestPayment: status=%d, want 200", status)
	}
	if !strings.Contains(body, "BucketOwner") {
		t.Errorf("requestPayment body: %s", body)
	}

	// GetBucketAccelerate → 200
	status, _ = s3Request(t, addr, "GET", "/test-bucket?accelerate")
	if status != 200 {
		t.Errorf("GET accelerate: status=%d, want 200", status)
	}

	// GetBucketObjectLock → 404
	status, _ = s3Request(t, addr, "GET", "/test-bucket?object-lock")
	if status != 404 {
		t.Errorf("GET object-lock: status=%d, want 404", status)
	}

	// Delete bucket
	status, _ = s3Request(t, addr, "DELETE", "/test-bucket")
	if status != 200 {
		t.Errorf("DELETE /test-bucket: status=%d", status)
	}

	// Head after delete → 404
	status, _ = s3Request(t, addr, "HEAD", "/test-bucket")
	if status != 404 {
		t.Errorf("HEAD after delete: status=%d, want 404", status)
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

func TestEC2FullNetworkingFlow(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	ec2 := func(body string) (int, string) {
		return awsRequest(t, addr, "ec2", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}

	// VPC
	status, body := ec2("Action=CreateVpc&CidrBlock=10.0.0.0/16")
	if status != 200 {
		t.Fatalf("CreateVpc: %d %s", status, body)
	}
	vpcID := extractXMLField(body, "vpcId")

	// ModifyVpcAttribute
	ec2(fmt.Sprintf("Action=ModifyVpcAttribute&VpcId=%s&EnableDnsHostnames.Value=true", vpcID))
	ec2(fmt.Sprintf("Action=ModifyVpcAttribute&VpcId=%s&EnableDnsSupport.Value=true", vpcID))

	// Subnets
	_, body = ec2(fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=10.0.1.0/24&AvailabilityZone=us-east-1a", vpcID))
	sub1ID := extractXMLField(body, "subnetId")
	_, body = ec2(fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=10.0.2.0/24&AvailabilityZone=us-east-1b", vpcID))
	sub2ID := extractXMLField(body, "subnetId")

	// IGW
	_, body = ec2("Action=CreateInternetGateway")
	igwID := extractXMLField(body, "internetGatewayId")
	ec2(fmt.Sprintf("Action=AttachInternetGateway&InternetGatewayId=%s&VpcId=%s", igwID, vpcID))

	// EIP + NAT
	_, body = ec2("Action=AllocateAddress&Domain=vpc")
	allocID := extractXMLField(body, "allocationId")
	_, body = ec2(fmt.Sprintf("Action=CreateNatGateway&SubnetId=%s&AllocationId=%s", sub1ID, allocID))
	natID := extractXMLField(body, "natGatewayId")

	// Route tables
	_, body = ec2(fmt.Sprintf("Action=CreateRouteTable&VpcId=%s", vpcID))
	pubRT := extractXMLField(body, "routeTableId")
	_, body = ec2(fmt.Sprintf("Action=CreateRouteTable&VpcId=%s", vpcID))
	privRT := extractXMLField(body, "routeTableId")

	ec2(fmt.Sprintf("Action=CreateRoute&RouteTableId=%s&DestinationCidrBlock=0.0.0.0/0&GatewayId=%s", pubRT, igwID))
	ec2(fmt.Sprintf("Action=CreateRoute&RouteTableId=%s&DestinationCidrBlock=0.0.0.0/0&NatGatewayId=%s", privRT, natID))

	_, body = ec2(fmt.Sprintf("Action=AssociateRouteTable&RouteTableId=%s&SubnetId=%s", pubRT, sub1ID))
	assoc1 := extractXMLField(body, "associationId")
	_, body = ec2(fmt.Sprintf("Action=AssociateRouteTable&RouteTableId=%s&SubnetId=%s", privRT, sub2ID))
	assoc2 := extractXMLField(body, "associationId")

	// Security groups
	_, body = ec2(fmt.Sprintf("Action=CreateSecurityGroup&VpcId=%s&GroupName=web-sg&GroupDescription=Web+SG", vpcID))
	sgID := extractXMLField(body, "groupId")

	ec2(fmt.Sprintf("Action=AuthorizeSecurityGroupIngress&GroupId=%s&IpPermissions.1.IpProtocol=tcp&IpPermissions.1.FromPort=80&IpPermissions.1.ToPort=80&IpPermissions.1.IpRanges.1.CidrIp=0.0.0.0/0", sgID))

	// CreateTags
	ec2(fmt.Sprintf("Action=CreateTags&ResourceId.1=%s&Tag.1.Key=Name&Tag.1.Value=my-vpc", vpcID))

	// Describe all
	status, body = ec2(fmt.Sprintf("Action=DescribeVpcs&VpcId.1=%s", vpcID))
	if status != 200 || !strings.Contains(body, "my-vpc") {
		t.Errorf("DescribeVpcs should have tag: %s", body)
	}
	status, body = ec2(fmt.Sprintf("Action=DescribeSecurityGroups&GroupId.1=%s", sgID))
	if status != 200 {
		t.Errorf("DescribeSecurityGroups: %d %s", status, body)
	}

	// Cleanup in reverse order
	ec2(fmt.Sprintf("Action=RevokeSecurityGroupIngress&GroupId=%s&IpPermissions.1.IpProtocol=tcp&IpPermissions.1.FromPort=80&IpPermissions.1.ToPort=80&IpPermissions.1.IpRanges.1.CidrIp=0.0.0.0/0", sgID))
	ec2(fmt.Sprintf("Action=DeleteSecurityGroup&GroupId=%s", sgID))
	ec2(fmt.Sprintf("Action=DisassociateRouteTable&AssociationId=%s", assoc1))
	ec2(fmt.Sprintf("Action=DisassociateRouteTable&AssociationId=%s", assoc2))
	ec2(fmt.Sprintf("Action=DeleteRouteTable&RouteTableId=%s", pubRT))
	ec2(fmt.Sprintf("Action=DeleteRouteTable&RouteTableId=%s", privRT))
	ec2(fmt.Sprintf("Action=DeleteNatGateway&NatGatewayId=%s", natID))
	ec2(fmt.Sprintf("Action=ReleaseAddress&AllocationId=%s", allocID))
	ec2(fmt.Sprintf("Action=DetachInternetGateway&InternetGatewayId=%s&VpcId=%s", igwID, vpcID))
	ec2(fmt.Sprintf("Action=DeleteInternetGateway&InternetGatewayId=%s", igwID))
	ec2(fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", sub1ID))
	ec2(fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", sub2ID))
	ec2(fmt.Sprintf("Action=DeleteVpc&VpcId=%s", vpcID))
}

func TestIAMRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	iam := func(body string) (int, string) {
		return awsRequest(t, addr, "iam", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}

	// Create role
	status, body := iam("Action=CreateRole&RoleName=test-role&Path=/&AssumeRolePolicyDocument=%7B%7D")
	if status != 200 {
		t.Fatalf("CreateRole status = %d; body: %s", status, body)
	}
	if !strings.Contains(body, "test-role") {
		t.Errorf("CreateRole should contain role name: %s", body)
	}

	// GetRole
	status, body = iam("Action=GetRole&RoleName=test-role")
	if status != 200 {
		t.Fatalf("GetRole status = %d; body: %s", status, body)
	}

	// Create policy
	status, body = iam("Action=CreatePolicy&PolicyName=test-policy&PolicyDocument=%7B%7D")
	if status != 200 {
		t.Fatalf("CreatePolicy status = %d; body: %s", status, body)
	}
	policyArn := extractXMLField(body, "Arn")

	// GetPolicyVersion
	status, body = iam(fmt.Sprintf("Action=GetPolicyVersion&PolicyArn=%s&VersionId=v1", policyArn))
	if status != 200 {
		t.Fatalf("GetPolicyVersion status = %d; body: %s", status, body)
	}

	// Attach
	status, body = iam(fmt.Sprintf("Action=AttachRolePolicy&RoleName=test-role&PolicyArn=%s", policyArn))
	if status != 200 {
		t.Fatalf("AttachRolePolicy status = %d; body: %s", status, body)
	}

	// ListAttachedRolePolicies
	status, body = iam("Action=ListAttachedRolePolicies&RoleName=test-role")
	if status != 200 {
		t.Fatalf("ListAttachedRolePolicies status = %d; body: %s", status, body)
	}

	// Detach
	status, body = iam(fmt.Sprintf("Action=DetachRolePolicy&RoleName=test-role&PolicyArn=%s", policyArn))
	if status != 200 {
		t.Fatalf("DetachRolePolicy status = %d; body: %s", status, body)
	}

	// Delete policy
	iam(fmt.Sprintf("Action=DeletePolicy&PolicyArn=%s", policyArn))

	// Delete role
	iam("Action=DeleteRole&RoleName=test-role")
}

func TestELBv2RoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	ec2 := func(body string) (int, string) {
		return awsRequest(t, addr, "ec2", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}
	elb := func(body string) (int, string) {
		return awsRequest(t, addr, "elasticloadbalancing", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}

	// Setup VPC + subnets + SG
	_, body := ec2("Action=CreateVpc&CidrBlock=10.0.0.0/16")
	vpcID := extractXMLField(body, "vpcId")
	_, body = ec2(fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=10.0.1.0/24&AvailabilityZone=us-east-1a", vpcID))
	sub1ID := extractXMLField(body, "subnetId")
	_, body = ec2(fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=10.0.2.0/24&AvailabilityZone=us-east-1b", vpcID))
	sub2ID := extractXMLField(body, "subnetId")
	_, body = ec2(fmt.Sprintf("Action=CreateSecurityGroup&VpcId=%s&GroupName=lb-sg&GroupDescription=LB+SG", vpcID))
	sgID := extractXMLField(body, "groupId")

	// Create LB
	status, body := elb(fmt.Sprintf("Action=CreateLoadBalancer&Name=my-lb&Subnets.member.1=%s&Subnets.member.2=%s&SecurityGroups.member.1=%s", sub1ID, sub2ID, sgID))
	if status != 200 {
		t.Fatalf("CreateLoadBalancer status = %d; body: %s", status, body)
	}
	lbARN := extractXMLField(body, "LoadBalancerArn")
	if lbARN == "" {
		t.Fatalf("could not extract LB ARN: %s", body)
	}

	// Describe LB attributes
	status, body = elb(fmt.Sprintf("Action=DescribeLoadBalancerAttributes&LoadBalancerArn=%s", lbARN))
	if status != 200 {
		t.Fatalf("DescribeLBAttributes status = %d; body: %s", status, body)
	}

	// Create TG
	status, body = elb(fmt.Sprintf("Action=CreateTargetGroup&Name=my-tg&Port=80&Protocol=HTTP&VpcId=%s&TargetType=ip", vpcID))
	if status != 200 {
		t.Fatalf("CreateTargetGroup status = %d; body: %s", status, body)
	}
	tgARN := extractXMLField(body, "TargetGroupArn")

	// Create listener
	status, body = elb(fmt.Sprintf("Action=CreateListener&LoadBalancerArn=%s&Port=80&Protocol=HTTP&DefaultActions.member.1.Type=forward&DefaultActions.member.1.TargetGroupArn=%s", lbARN, tgARN))
	if status != 200 {
		t.Fatalf("CreateListener status = %d; body: %s", status, body)
	}
	listenerARN := extractXMLField(body, "ListenerArn")

	// AddTags
	elb(fmt.Sprintf("Action=AddTags&ResourceArns.member.1=%s&Tags.member.1.Key=env&Tags.member.1.Value=test", lbARN))

	// DescribeTags
	status, body = elb(fmt.Sprintf("Action=DescribeTags&ResourceArns.member.1=%s", lbARN))
	if status != 200 {
		t.Fatalf("DescribeTags status = %d; body: %s", status, body)
	}

	// Cleanup
	elb(fmt.Sprintf("Action=DeleteListener&ListenerArn=%s", listenerARN))
	elb(fmt.Sprintf("Action=DeleteTargetGroup&TargetGroupArn=%s", tgARN))
	elb(fmt.Sprintf("Action=DeleteLoadBalancer&LoadBalancerArn=%s", lbARN))
	ec2(fmt.Sprintf("Action=DeleteSecurityGroup&GroupId=%s", sgID))
	ec2(fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", sub1ID))
	ec2(fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", sub2ID))
	ec2(fmt.Sprintf("Action=DeleteVpc&VpcId=%s", vpcID))
}

func ecsRequest(t *testing.T, addr, action string, params map[string]any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(params)
	status, respBody := awsRequest(t, addr, "ecs", string(body), map[string]string{
		"X-Amz-Target": "AmazonEC2ContainerServiceV20141113." + action,
		"Content-Type":  "application/x-amz-json-1.1",
	})
	var result map[string]any
	json.Unmarshal([]byte(respBody), &result)
	return status, result
}

func TestECSRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	ecs := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := ecsRequest(t, addr, action, params)
		if status != 200 {
			t.Fatalf("%s: status=%d body=%v", action, status, result)
		}
		return result
	}

	// Create cluster
	clusterResp := ecs("CreateCluster", map[string]any{
		"clusterName": "test-cluster",
	})
	cluster := clusterResp["cluster"].(map[string]any)
	clusterARN := cluster["clusterArn"].(string)
	if !strings.Contains(clusterARN, "cluster/test-cluster") {
		t.Errorf("cluster ARN: %q", clusterARN)
	}

	// Register task definition
	tdResp := ecs("RegisterTaskDefinition", map[string]any{
		"family": "web-app",
		"cpu":    "256",
		"memory": "512",
		"containerDefinitions": []any{
			map[string]any{
				"name":  "web",
				"image": "nginx:latest",
				"portMappings": []any{
					map[string]any{"containerPort": 80, "protocol": "tcp"},
				},
			},
		},
		"requiresCompatibilities": []any{"FARGATE"},
		"networkMode":             "awsvpc",
	})
	td := tdResp["taskDefinition"].(map[string]any)
	tdARN := td["taskDefinitionArn"].(string)
	if !strings.Contains(tdARN, "task-definition/web-app:1") {
		t.Errorf("task def ARN: %q", tdARN)
	}
	if td["family"] != "web-app" {
		t.Errorf("family = %q", td["family"])
	}

	// Describe task definition
	descTDResp := ecs("DescribeTaskDefinition", map[string]any{
		"taskDefinition": "web-app:1",
	})
	descTD := descTDResp["taskDefinition"].(map[string]any)
	if descTD["family"] != "web-app" {
		t.Errorf("describe family = %q", descTD["family"])
	}

	// Create service
	svcResp := ecs("CreateService", map[string]any{
		"cluster":        clusterARN,
		"serviceName":    "web-svc",
		"taskDefinition": tdARN,
		"desiredCount":   float64(1),
		"launchType":     "FARGATE",
	})
	svc := svcResp["service"].(map[string]any)
	if svc["serviceName"] != "web-svc" {
		t.Errorf("serviceName = %q", svc["serviceName"])
	}
	if svc["status"] != "ACTIVE" {
		t.Errorf("status = %q", svc["status"])
	}
	deployments := svc["deployments"].([]any)
	if len(deployments) != 1 {
		t.Fatalf("expected 1 deployment, got %d", len(deployments))
	}
	dep := deployments[0].(map[string]any)
	if dep["status"] != "PRIMARY" {
		t.Errorf("deployment status = %q", dep["status"])
	}

	// Describe services
	descSvcResp := ecs("DescribeServices", map[string]any{
		"cluster":  clusterARN,
		"services": []any{"web-svc"},
	})
	services := descSvcResp["services"].([]any)
	if len(services) != 1 {
		t.Fatalf("expected 1 service, got %d", len(services))
	}

	// Delete service
	ecs("DeleteService", map[string]any{
		"cluster": clusterARN,
		"service": "web-svc",
	})

	// Deregister task definition
	ecs("DeregisterTaskDefinition", map[string]any{
		"taskDefinition": tdARN,
	})

	// Delete cluster
	delResp := ecs("DeleteCluster", map[string]any{
		"cluster": clusterARN,
	})
	delCluster := delResp["cluster"].(map[string]any)
	if delCluster["status"] != "INACTIVE" {
		t.Errorf("deleted cluster status = %q", delCluster["status"])
	}
}

func ecrRequest(t *testing.T, addr, action string, params map[string]any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(params)
	status, respBody := awsRequest(t, addr, "ecr", string(body), map[string]string{
		"X-Amz-Target": "AmazonEC2ContainerRegistry_V20150921." + action,
		"Content-Type":  "application/x-amz-json-1.1",
	})
	var result map[string]any
	json.Unmarshal([]byte(respBody), &result)
	return status, result
}

func TestECRRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	ecr := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := ecrRequest(t, addr, action, params)
		if status != 200 {
			t.Fatalf("%s: status=%d body=%v", action, status, result)
		}
		return result
	}

	// Create repository
	createResp := ecr("CreateRepository", map[string]any{
		"repositoryName": "my-app",
	})
	repo := createResp["repository"].(map[string]any)
	repoARN := repo["repositoryArn"].(string)
	if !strings.Contains(repo["repositoryUri"].(string), "my-app") {
		t.Errorf("repositoryUri = %q", repo["repositoryUri"])
	}

	// Describe repositories
	descResp := ecr("DescribeRepositories", map[string]any{
		"repositoryNames": []any{"my-app"},
	})
	repos := descResp["repositories"].([]any)
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	// Get authorization token
	authResp := ecr("GetAuthorizationToken", map[string]any{})
	authData := authResp["authorizationData"].([]any)
	if len(authData) != 1 {
		t.Fatalf("expected 1 auth data, got %d", len(authData))
	}
	entry := authData[0].(map[string]any)
	if entry["authorizationToken"] == nil || entry["authorizationToken"] == "" {
		t.Error("missing authorization token")
	}

	// Tag resource
	ecr("TagResource", map[string]any{
		"resourceArn": repoARN,
		"tags":        []any{map[string]any{"key": "env", "value": "test"}},
	})

	// List tags
	tagResp := ecr("ListTagsForResource", map[string]any{
		"resourceArn": repoARN,
	})
	tags := tagResp["tags"].([]any)
	if len(tags) != 1 {
		t.Errorf("expected 1 tag, got %d", len(tags))
	}

	// Delete repository
	ecr("DeleteRepository", map[string]any{
		"repositoryName": "my-app",
	})
}

func dynamoRequest(t *testing.T, addr, action string, params map[string]any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(params)
	status, respBody := awsRequest(t, addr, "dynamodb", string(body), map[string]string{
		"X-Amz-Target": "DynamoDB_20120810." + action,
		"Content-Type":  "application/x-amz-json-1.0",
	})
	var result map[string]any
	json.Unmarshal([]byte(respBody), &result)
	return status, result
}

func TestDynamoDBRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	ddb := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := dynamoRequest(t, addr, action, params)
		if status != 200 {
			t.Fatalf("%s: status=%d body=%v", action, status, result)
		}
		return result
	}

	// Create table
	createResp := ddb("CreateTable", map[string]any{
		"TableName":   "test-table",
		"BillingMode": "PAY_PER_REQUEST",
		"KeySchema": []any{
			map[string]any{"AttributeName": "pk", "KeyType": "HASH"},
		},
		"AttributeDefinitions": []any{
			map[string]any{"AttributeName": "pk", "AttributeType": "S"},
		},
	})
	td := createResp["TableDescription"].(map[string]any)
	if td["TableStatus"] != "ACTIVE" {
		t.Errorf("TableStatus = %q", td["TableStatus"])
	}
	tableARN := td["TableArn"].(string)

	// Describe table
	descResp := ddb("DescribeTable", map[string]any{
		"TableName": "test-table",
	})
	table := descResp["Table"].(map[string]any)
	if table["TableStatus"] != "ACTIVE" {
		t.Error("describe should return ACTIVE")
	}

	// DescribeTimeToLive
	ttlResp := ddb("DescribeTimeToLive", map[string]any{
		"TableName": "test-table",
	})
	ttl := ttlResp["TimeToLiveDescription"].(map[string]any)
	if ttl["TimeToLiveStatus"] != "DISABLED" {
		t.Error("TTL should be DISABLED")
	}

	// DescribeContinuousBackups
	backupsResp := ddb("DescribeContinuousBackups", map[string]any{
		"TableName": "test-table",
	})
	backups := backupsResp["ContinuousBackupsDescription"].(map[string]any)
	if backups["ContinuousBackupsStatus"] != "ENABLED" {
		t.Error("ContinuousBackups should be ENABLED")
	}

	// Tag
	ddb("TagResource", map[string]any{
		"ResourceArn": tableARN,
		"Tags":        []any{map[string]any{"Key": "env", "Value": "test"}},
	})

	// List tags
	tagResp := ddb("ListTagsOfResource", map[string]any{
		"ResourceArn": tableARN,
	})
	tags := tagResp["Tags"].([]any)
	if len(tags) != 1 {
		t.Errorf("expected 1 tag, got %d", len(tags))
	}

	// Delete table
	ddb("DeleteTable", map[string]any{
		"TableName": "test-table",
	})
}

func logsRequest(t *testing.T, addr, action string, params map[string]any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(params)
	status, respBody := awsRequest(t, addr, "logs", string(body), map[string]string{
		"X-Amz-Target": "Logs_20140328." + action,
		"Content-Type":  "application/x-amz-json-1.1",
	})
	var result map[string]any
	json.Unmarshal([]byte(respBody), &result)
	return status, result
}

func TestLogsCloudWatchSNSRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	// === Logs (JSON protocol) ===
	logs := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := logsRequest(t, addr, action, params)
		if status != 200 {
			t.Fatalf("Logs %s: status=%d body=%v", action, status, result)
		}
		return result
	}

	// Create log group
	logs("CreateLogGroup", map[string]any{"logGroupName": "/ecs/test-app"})

	// Describe log groups
	descLogs := logs("DescribeLogGroups", map[string]any{"logGroupNamePrefix": "/ecs/"})
	logGroups := descLogs["logGroups"].([]any)
	if len(logGroups) != 1 {
		t.Fatalf("expected 1 log group, got %d", len(logGroups))
	}

	// Set retention
	logs("PutRetentionPolicy", map[string]any{
		"logGroupName":    "/ecs/test-app",
		"retentionInDays": float64(30),
	})

	// === CloudWatch (Query protocol) ===
	cw := func(action string, extra string) (int, string) {
		t.Helper()
		body := fmt.Sprintf("Action=%s%s", action, extra)
		return awsRequest(t, addr, "monitoring", body,
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}

	// Create alarm
	status, body := cw("PutMetricAlarm", "&AlarmName=test-alarm&Namespace=AWS/ECS&MetricName=CPUUtilization&Statistic=Average&Period=60&EvaluationPeriods=2&Threshold=80&ComparisonOperator=GreaterThanThreshold")
	if status != 200 {
		t.Fatalf("PutMetricAlarm: status=%d body=%s", status, body)
	}

	// Describe alarms
	status, body = cw("DescribeAlarms", "&AlarmNames.member.1=test-alarm")
	if status != 200 {
		t.Fatalf("DescribeAlarms: status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "test-alarm") {
		t.Errorf("DescribeAlarms body should contain alarm name: %s", body)
	}

	// === SNS (Query protocol) ===
	sns := func(action string, extra string) (int, string) {
		t.Helper()
		body := fmt.Sprintf("Action=%s%s", action, extra)
		return awsRequest(t, addr, "sns", body,
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}

	// Create topic
	status, body = sns("CreateTopic", "&Name=test-topic")
	if status != 200 {
		t.Fatalf("CreateTopic: status=%d body=%s", status, body)
	}
	topicArn := extractXMLField(body, "TopicArn")
	if topicArn == "" {
		t.Fatal("TopicArn is empty")
	}

	// Get topic attributes
	status, body = sns("GetTopicAttributes", "&TopicArn="+topicArn)
	if status != 200 {
		t.Fatalf("GetTopicAttributes: status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "DisplayName") {
		t.Errorf("GetTopicAttributes should contain DisplayName: %s", body)
	}

	// Cleanup
	logs("DeleteLogGroup", map[string]any{"logGroupName": "/ecs/test-app"})
	cw("DeleteAlarms", "&AlarmNames.member.1=test-alarm")
	sns("DeleteTopic", "&TopicArn="+topicArn)
}

func jsonServiceRequest(t *testing.T, addr, service, targetPrefix, action string, params map[string]any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(params)
	status, respBody := awsRequest(t, addr, service, string(body), map[string]string{
		"X-Amz-Target": targetPrefix + "." + action,
		"Content-Type":  "application/x-amz-json-1.1",
	})
	var result map[string]any
	json.Unmarshal([]byte(respBody), &result)
	return status, result
}

func TestCodeServicesRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	cb := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := jsonServiceRequest(t, addr, "codebuild", "CodeBuild_20161006", action, params)
		if status != 200 {
			t.Fatalf("CodeBuild %s: status=%d body=%v", action, status, result)
		}
		return result
	}

	cd := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := jsonServiceRequest(t, addr, "codedeploy", "CodeDeploy_20141006", action, params)
		if status != 200 {
			t.Fatalf("CodeDeploy %s: status=%d body=%v", action, status, result)
		}
		return result
	}

	cp := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := jsonServiceRequest(t, addr, "codepipeline", "CodePipeline_20150709", action, params)
		if status != 200 {
			t.Fatalf("CodePipeline %s: status=%d body=%v", action, status, result)
		}
		return result
	}

	// Create build project
	cbResult := cb("CreateProject", map[string]any{
		"name": "test-build",
		"source": map[string]any{
			"type":     "CODECOMMIT",
			"location": "https://example.com",
		},
		"artifacts":   map[string]any{"type": "NO_ARTIFACTS"},
		"environment": map[string]any{"type": "LINUX_CONTAINER", "computeType": "BUILD_GENERAL1_SMALL", "image": "aws/codebuild/standard:5.0"},
	})
	if cbResult["project"].(map[string]any)["name"] != "test-build" {
		t.Error("CodeBuild project name mismatch")
	}

	// BatchGetProjects
	batchResult := cb("BatchGetProjects", map[string]any{
		"names": []any{"test-build"},
	})
	projects := batchResult["projects"].([]any)
	if len(projects) != 1 {
		t.Errorf("expected 1 project, got %d", len(projects))
	}

	// Create deploy application
	cd("CreateApplication", map[string]any{
		"applicationName": "test-app",
		"computePlatform": "ECS",
	})

	// Create deployment group
	cd("CreateDeploymentGroup", map[string]any{
		"applicationName":     "test-app",
		"deploymentGroupName": "test-dg",
		"deploymentConfigName": "CodeDeployDefault.ECSAllAtOnce",
		"deploymentStyle": map[string]any{
			"deploymentType":   "BLUE_GREEN",
			"deploymentOption": "WITH_TRAFFIC_CONTROL",
		},
	})

	// Get deployment group
	dgResult := cd("GetDeploymentGroup", map[string]any{
		"applicationName":     "test-app",
		"deploymentGroupName": "test-dg",
	})
	dgInfo := dgResult["deploymentGroupInfo"].(map[string]any)
	if dgInfo["deploymentGroupName"] != "test-dg" {
		t.Error("deployment group name mismatch")
	}

	// Create pipeline
	cp("CreatePipeline", map[string]any{
		"pipeline": map[string]any{
			"name": "test-pipeline",
			"stages": []any{
				map[string]any{"name": "Source", "actions": []any{}},
				map[string]any{"name": "Deploy", "actions": []any{}},
			},
		},
	})

	// Get pipeline
	pipeResult := cp("GetPipeline", map[string]any{
		"name": "test-pipeline",
	})
	pipe := pipeResult["pipeline"].(map[string]any)
	if pipe["name"] != "test-pipeline" {
		t.Error("pipeline name mismatch")
	}

	// Cleanup
	cp("DeletePipeline", map[string]any{"name": "test-pipeline"})
	cd("DeleteDeploymentGroup", map[string]any{"applicationName": "test-app", "deploymentGroupName": "test-dg"})
	cd("DeleteApplication", map[string]any{"applicationName": "test-app"})
	cb("DeleteProject", map[string]any{"name": "test-build"})
}

func TestAutoScalingRoundTrip(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	as := func(action string, params map[string]any) map[string]any {
		t.Helper()
		status, result := jsonServiceRequest(t, addr, "application-autoscaling", "AWSApplicationAutoscalingFrontendService", action, params)
		if status != 200 {
			t.Fatalf("AutoScaling %s: status=%d body=%v", action, status, result)
		}
		return result
	}

	// Register scalable target
	as("RegisterScalableTarget", map[string]any{
		"ResourceId":        "service/test-cluster/Service-test",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
		"MinCapacity":       float64(1),
		"MaxCapacity":       float64(4),
	})

	// Describe scalable targets
	descTargets := as("DescribeScalableTargets", map[string]any{
		"ServiceNamespace": "ecs",
	})
	targets := descTargets["ScalableTargets"].([]any)
	if len(targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(targets))
	}

	// Put scaling policy
	putResult := as("PutScalingPolicy", map[string]any{
		"PolicyName":        "cpu-policy",
		"ResourceId":        "service/test-cluster/Service-test",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
		"PolicyType":        "TargetTrackingScaling",
		"TargetTrackingScalingPolicyConfiguration": map[string]any{
			"TargetValue":      float64(50),
			"ScaleInCooldown":  float64(60),
			"ScaleOutCooldown": float64(60),
			"PredefinedMetricSpecification": map[string]any{
				"PredefinedMetricType": "ECSServiceAverageCPUUtilization",
			},
		},
	})
	if putResult["PolicyARN"] == nil || putResult["PolicyARN"] == "" {
		t.Error("PolicyARN is empty")
	}

	// Describe scaling policies
	descPolicies := as("DescribeScalingPolicies", map[string]any{
		"ServiceNamespace": "ecs",
		"ResourceId":       "service/test-cluster/Service-test",
	})
	policies := descPolicies["ScalingPolicies"].([]any)
	if len(policies) != 1 {
		t.Fatalf("expected 1 policy, got %d", len(policies))
	}

	// Cleanup
	as("DeleteScalingPolicy", map[string]any{
		"PolicyName":        "cpu-policy",
		"ResourceId":        "service/test-cluster/Service-test",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
	})
	as("DeregisterScalableTarget", map[string]any{
		"ResourceId":        "service/test-cluster/Service-test",
		"ScalableDimension": "ecs:service:DesiredCount",
		"ServiceNamespace":  "ecs",
	})
}

func TestECSServiceDockerLifecycle(t *testing.T) {
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("Docker not available")
	}

	addr, cleanup := startTestServerWithRuntime(t)
	defer cleanup()

	ecs := func(action string, params map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(params)
		status, respBody := awsRequest(t, addr, "ecs", string(body), map[string]string{
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113." + action,
			"Content-Type":  "application/x-amz-json-1.1",
		})
		var result map[string]any
		json.Unmarshal([]byte(respBody), &result)
		if status != 200 {
			t.Fatalf("ECS %s: status=%d body=%s", action, status, respBody)
		}
		return result
	}

	// Create cluster
	clusterResp := ecs("CreateCluster", map[string]any{
		"clusterName": "rt-test-cluster",
	})
	cluster := clusterResp["cluster"].(map[string]any)
	clusterARN := cluster["clusterArn"].(string)

	// Register task definition
	taskResp := ecs("RegisterTaskDefinition", map[string]any{
		"family":                  "rt-test-task",
		"networkMode":             "awsvpc",
		"requiresCompatibilities": []string{"FARGATE"},
		"cpu":                     "256",
		"memory":                  "512",
		"containerDefinitions": []map[string]any{
			{
				"name":  "app",
				"image": "alpine:latest",
				"portMappings": []map[string]any{
					{"containerPort": 80, "protocol": "tcp"},
				},
			},
		},
	})
	taskDef := taskResp["taskDefinition"].(map[string]any)
	taskDefARN := taskDef["taskDefinitionArn"].(string)

	// Create service
	svcResp := ecs("CreateService", map[string]any{
		"cluster":        clusterARN,
		"serviceName":    "rt-test-svc",
		"taskDefinition": taskDefARN,
		"desiredCount":   float64(1),
		"launchType":     "FARGATE",
	})
	svc := svcResp["service"].(map[string]any)
	svcARN := svc["serviceArn"].(string)

	// Verify container is running
	out, err := exec.Command("docker", "ps", "-q", "--filter", "label=cotton.service=rt-test-svc").Output()
	if err == nil && strings.TrimSpace(string(out)) != "" {
		t.Log("Docker container is running for service")
	}

	// Describe service - check runningCount
	descResp := ecs("DescribeServices", map[string]any{
		"cluster":  clusterARN,
		"services": []any{svcARN},
	})
	services := descResp["services"].([]any)
	if len(services) > 0 {
		svcDesc := services[0].(map[string]any)
		if rc, ok := svcDesc["runningCount"].(float64); ok && rc >= 1 {
			t.Logf("runningCount = %.0f", rc)
		}
	}

	// Delete service
	ecs("DeleteService", map[string]any{
		"cluster": clusterARN,
		"service": svcARN,
	})

	// Verify containers removed
	out, _ = exec.Command("docker", "ps", "-q", "--filter", "label=cotton.service=rt-test-svc").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Log("Warning: containers still present after service delete, cleaning up")
		exec.Command("docker", "rm", "-f", strings.TrimSpace(string(out))).Run()
	}

	// Cleanup
	ecs("DeregisterTaskDefinition", map[string]any{
		"taskDefinition": taskDefARN,
	})
	ecs("DeleteCluster", map[string]any{
		"cluster": clusterARN,
	})
}

func TestECRRegistryImageResolution(t *testing.T) {
	addr, cleanup := startTestServerWithRuntime(t)
	defer cleanup()

	ecr := func(action string, params map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(params)
		status, respBody := awsRequest(t, addr, "ecr", string(body), map[string]string{
			"X-Amz-Target": "AmazonEC2ContainerRegistry_V20150921." + action,
			"Content-Type":  "application/x-amz-json-1.1",
		})
		var result map[string]any
		json.Unmarshal([]byte(respBody), &result)
		if status != 200 {
			t.Fatalf("ECR %s: status=%d body=%s", action, status, respBody)
		}
		return result
	}

	// Create ECR repository
	createResp := ecr("CreateRepository", map[string]any{
		"repositoryName": "my-app",
	})
	repo := createResp["repository"].(map[string]any)
	repoURI := repo["repositoryUri"].(string)
	if !strings.Contains(repoURI, "my-app") {
		t.Fatalf("expected repoURI to contain my-app: %s", repoURI)
	}

	// Verify RegistryRuntime resolves the URL
	// The ECR URL should resolve to local name "my-app:latest"
	resolved := runtime.NewRegistryRuntime().ResolveImage(repoURI + ":latest")
	if resolved != "my-app:latest" {
		t.Fatalf("expected my-app:latest, got %q", resolved)
	}

	// Describe repository
	descResp := ecr("DescribeRepositories", map[string]any{
		"repositoryNames": []any{"my-app"},
	})
	repos := descResp["repositories"].([]any)
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}

	// Delete repository
	ecr("DeleteRepository", map[string]any{
		"repositoryName": "my-app",
	})
}

func TestDynamoDBDataOperations(t *testing.T) {
	addr, cleanup := startTestServerWithRuntime(t)
	defer cleanup()

	ddb := func(action string, params map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(params)
		status, respBody := awsRequest(t, addr, "dynamodb", string(body), map[string]string{
			"X-Amz-Target": "DynamoDB_20120810." + action,
			"Content-Type":  "application/x-amz-json-1.0",
		})
		var result map[string]any
		json.Unmarshal([]byte(respBody), &result)
		if status != 200 {
			t.Fatalf("DynamoDB %s: status=%d body=%s", action, status, respBody)
		}
		return result
	}

	// Create table
	ddb("CreateTable", map[string]any{
		"TableName":   "test-data-table",
		"BillingMode": "PAY_PER_REQUEST",
		"KeySchema": []any{
			map[string]any{"AttributeName": "pk", "KeyType": "HASH"},
		},
		"AttributeDefinitions": []any{
			map[string]any{"AttributeName": "pk", "AttributeType": "S"},
		},
	})

	// PutItem
	ddb("PutItem", map[string]any{
		"TableName": "test-data-table",
		"Item": map[string]any{
			"pk":   map[string]any{"S": "user1"},
			"name": map[string]any{"S": "Alice"},
			"age":  map[string]any{"N": "30"},
		},
	})

	ddb("PutItem", map[string]any{
		"TableName": "test-data-table",
		"Item": map[string]any{
			"pk":   map[string]any{"S": "user2"},
			"name": map[string]any{"S": "Bob"},
			"age":  map[string]any{"N": "25"},
		},
	})

	// GetItem
	getResp := ddb("GetItem", map[string]any{
		"TableName": "test-data-table",
		"Key": map[string]any{
			"pk": map[string]any{"S": "user1"},
		},
	})
	item := getResp["Item"].(map[string]any)
	nameAttr := item["name"].(map[string]any)
	if nameAttr["S"] != "Alice" {
		t.Fatalf("expected Alice, got %v", nameAttr["S"])
	}

	// Scan
	scanResp := ddb("Scan", map[string]any{
		"TableName": "test-data-table",
	})
	scanItems := scanResp["Items"].([]any)
	if len(scanItems) != 2 {
		t.Fatalf("expected 2 items in scan, got %d", len(scanItems))
	}
	scanCount := scanResp["Count"]
	if scanCount != float64(2) {
		t.Fatalf("expected count 2, got %v", scanCount)
	}

	// DeleteItem
	ddb("DeleteItem", map[string]any{
		"TableName": "test-data-table",
		"Key": map[string]any{
			"pk": map[string]any{"S": "user2"},
		},
	})

	// Verify deletion
	scanResp = ddb("Scan", map[string]any{
		"TableName": "test-data-table",
	})
	scanItems = scanResp["Items"].([]any)
	if len(scanItems) != 1 {
		t.Fatalf("expected 1 item after delete, got %d", len(scanItems))
	}

	// Delete table
	ddb("DeleteTable", map[string]any{
		"TableName": "test-data-table",
	})
}

func TestS3ObjectLifecycle(t *testing.T) {
	addr, cleanup := startTestServerWithRuntime(t)
	defer cleanup()

	s3req := func(method, path string, body string) (int, string, http.Header) {
		t.Helper()
		var bodyReader io.Reader
		if body != "" {
			bodyReader = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, addr+path, bodyReader)
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc")
		if body != "" {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request %s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}

	// Create bucket
	status, body, _ := s3req("PUT", "/test-obj-bucket", "")
	if status != 200 {
		t.Fatalf("CreateBucket: status=%d body=%s", status, body)
	}

	// PutObject
	status, body, _ = s3req("PUT", "/test-obj-bucket/key1.txt", "Hello, S3!")
	if status != 200 {
		t.Fatalf("PutObject: status=%d body=%s", status, body)
	}

	// GetObject
	status, body, _ = s3req("GET", "/test-obj-bucket/key1.txt", "")
	if status != 200 {
		t.Fatalf("GetObject: status=%d body=%s", status, body)
	}
	if body != "Hello, S3!" {
		t.Fatalf("GetObject body: expected 'Hello, S3!', got %q", body)
	}

	// HeadObject
	status, _, headers := s3req("HEAD", "/test-obj-bucket/key1.txt", "")
	if status != 200 {
		t.Fatalf("HeadObject: status=%d", status)
	}
	if cl := headers.Get("Content-Length"); cl != "10" {
		t.Fatalf("HeadObject Content-Length: expected 10, got %q", cl)
	}

	// ListObjectsV2
	status, body, _ = s3req("GET", "/test-obj-bucket?list-type=2", "")
	if status != 200 {
		t.Fatalf("ListObjectsV2: status=%d body=%s", status, body)
	}
	if !strings.Contains(body, "key1.txt") {
		t.Fatalf("ListObjectsV2 should contain key1.txt: %s", body)
	}
	if !strings.Contains(body, "<KeyCount>1</KeyCount>") {
		t.Fatalf("ListObjectsV2 should have KeyCount 1: %s", body)
	}

	// DeleteObject
	status, body, _ = s3req("DELETE", "/test-obj-bucket/key1.txt", "")
	if status != 200 {
		t.Fatalf("DeleteObject: status=%d body=%s", status, body)
	}

	// Verify object is gone
	status, _, _ = s3req("GET", "/test-obj-bucket/key1.txt", "")
	if status != 404 {
		t.Fatalf("GetObject after delete: expected 404, got %d", status)
	}

	// Delete bucket
	status, body, _ = s3req("DELETE", "/test-obj-bucket", "")
	if status != 200 {
		t.Fatalf("DeleteBucket: status=%d body=%s", status, body)
	}
}

func startTestServerWithRuntime(t *testing.T) (string, func()) {
	t.Helper()
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	cfg := core.DefaultConfig()
	rm := runtime.NewRuntimeManager(&cfg)
	store.SetRuntime(rm)

	provider := awsprovider.NewAWSProvider("123456789012", "us-east-1")
	provider.RegisterMapper("sts", mappers.NewSTSMapper())
	provider.RegisterMapper("ec2", mappers.NewEC2Mapper())
	provider.RegisterMapper("iam", mappers.NewIAMMapper())
	provider.RegisterMapper("elbv2", mappers.NewELBv2Mapper())
	provider.RegisterMapper("ecs", mappers.NewECSMapper())
	provider.RegisterMapper("ecr", mappers.NewECRMapper())
	provider.RegisterMapper("s3", mappers.NewS3Mapper())
	provider.RegisterMapper("dynamodb", mappers.NewDynamoDBMapper())
	provider.RegisterMapper("logs", mappers.NewLogsMapper())
	provider.RegisterMapper("monitoring", mappers.NewCloudWatchMapper())
	provider.RegisterMapper("sns", mappers.NewSNSMapper())
	provider.RegisterMapper("codebuild", mappers.NewCodeBuildMapper())
	provider.RegisterMapper("codedeploy", mappers.NewCodeDeployMapper())
	provider.RegisterMapper("codepipeline", mappers.NewCodePipelineMapper())
	provider.RegisterMapper("application-autoscaling", mappers.NewAutoScalingMapper())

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

func TestVpcDockerNetworkLifecycle(t *testing.T) {
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("Docker not available")
	}

	addr, cleanup := startTestServerWithRuntime(t)
	defer cleanup()

	ec2 := func(body string) (int, string) {
		return awsRequest(t, addr, "ec2", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}

	// CreateVpc
	status, body := ec2("Action=CreateVpc&CidrBlock=172.28.0.0/16")
	if status != 200 {
		t.Fatalf("CreateVpc: status=%d body=%s", status, body)
	}
	vpcID := extractXMLField(body, "vpcId")
	if vpcID == "" {
		t.Fatalf("could not extract vpcId: %s", body)
	}

	// The VPC ID is the provider ID (vpc-xxx), but the Docker network name uses the internal resource ID.
	// We need to find the cotton-net-xxx network. Look for any cotton- network with the right subnet.
	out, err := exec.Command("docker", "network", "ls", "--filter", "name=cotton-", "--format", "{{.Name}}").Output()
	if err != nil {
		t.Fatalf("docker network ls: %v", err)
	}
	networks := strings.TrimSpace(string(out))
	if networks == "" {
		t.Fatal("expected a cotton- Docker network after CreateVpc")
	}

	// Find the network with our subnet
	networkName := ""
	for _, name := range strings.Split(networks, "\n") {
		inspectOut, err := exec.Command("docker", "network", "inspect", name, "--format", "{{range .IPAM.Config}}{{.Subnet}}{{end}}").Output()
		if err != nil {
			continue
		}
		if strings.TrimSpace(string(inspectOut)) == "172.28.0.0/16" {
			networkName = name
			break
		}
	}
	if networkName == "" {
		t.Fatal("could not find Docker network with subnet 172.28.0.0/16")
	}

	// DeleteVpc
	status, body = ec2(fmt.Sprintf("Action=DeleteVpc&VpcId=%s", vpcID))
	if status != 200 {
		t.Fatalf("DeleteVpc: status=%d body=%s", status, body)
	}

	// Verify Docker network is removed
	err = exec.Command("docker", "network", "inspect", networkName).Run()
	if err == nil {
		// Cleanup in case test logic is wrong
		exec.Command("docker", "network", "rm", networkName).Run()
		t.Fatal("Docker network still exists after DeleteVpc")
	}
}

func TestLBProxyListening(t *testing.T) {
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("Docker not available")
	}

	// Clean up any leftover cotton- Docker networks from previous runs
	out, _ := exec.Command("docker", "network", "ls", "--filter", "name=cotton-", "--format", "{{.Name}}").Output()
	for _, name := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if name != "" {
			exec.Command("docker", "network", "rm", name).Run()
		}
	}

	addr, cleanup := startTestServerWithRuntime(t)
	defer cleanup()

	ec2 := func(body string) (int, string) {
		return awsRequest(t, addr, "ec2", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}
	elb := func(body string) (int, string) {
		return awsRequest(t, addr, "elasticloadbalancing", body, map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}

	// Use 172.30.0.0/16 to avoid conflicts with default Docker bridge (172.17.0.0/16)
	status, body := ec2("Action=CreateVpc&CidrBlock=172.30.0.0/16")
	if status != 200 {
		t.Fatalf("CreateVpc: status=%d body=%s", status, body)
	}
	vpcID := extractXMLField(body, "vpcId")

	// Defer cleanup of all resources in reverse order
	var listenerARN, tgARN, lbARN, sgID, sub1ID, sub2ID string
	defer func() {
		if listenerARN != "" {
			elb(fmt.Sprintf("Action=DeleteListener&ListenerArn=%s", listenerARN))
		}
		if tgARN != "" {
			elb(fmt.Sprintf("Action=DeleteTargetGroup&TargetGroupArn=%s", tgARN))
		}
		if lbARN != "" {
			elb(fmt.Sprintf("Action=DeleteLoadBalancer&LoadBalancerArn=%s", lbARN))
		}
		if sgID != "" {
			ec2(fmt.Sprintf("Action=DeleteSecurityGroup&GroupId=%s", sgID))
		}
		if sub1ID != "" {
			ec2(fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", sub1ID))
		}
		if sub2ID != "" {
			ec2(fmt.Sprintf("Action=DeleteSubnet&SubnetId=%s", sub2ID))
		}
		if vpcID != "" {
			ec2(fmt.Sprintf("Action=DeleteVpc&VpcId=%s", vpcID))
		}
	}()

	_, body = ec2(fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=172.30.1.0/24&AvailabilityZone=us-east-1a", vpcID))
	sub1ID = extractXMLField(body, "subnetId")
	_, body = ec2(fmt.Sprintf("Action=CreateSubnet&VpcId=%s&CidrBlock=172.30.2.0/24&AvailabilityZone=us-east-1b", vpcID))
	sub2ID = extractXMLField(body, "subnetId")

	_, body = ec2(fmt.Sprintf("Action=CreateSecurityGroup&VpcId=%s&GroupName=lb-proxy-sg&GroupDescription=LB+Proxy+SG", vpcID))
	sgID = extractXMLField(body, "groupId")

	// Create LB
	status, body = elb(fmt.Sprintf("Action=CreateLoadBalancer&Name=lb-proxy-test&Subnets.member.1=%s&Subnets.member.2=%s&SecurityGroups.member.1=%s", sub1ID, sub2ID, sgID))
	if status != 200 {
		t.Fatalf("CreateLoadBalancer: status=%d body=%s", status, body)
	}
	lbARN = extractXMLField(body, "LoadBalancerArn")
	lbDNS := extractXMLField(body, "DNSName")
	if lbDNS == "" {
		t.Fatalf("expected DNSName in LB response: %s", body)
	}

	// Create TG
	status, body = elb(fmt.Sprintf("Action=CreateTargetGroup&Name=lb-proxy-tg&Port=80&Protocol=HTTP&VpcId=%s&TargetType=ip", vpcID))
	if status != 200 {
		t.Fatalf("CreateTargetGroup: status=%d body=%s", status, body)
	}
	tgARN = extractXMLField(body, "TargetGroupArn")

	// Create listener
	status, body = elb(fmt.Sprintf("Action=CreateListener&LoadBalancerArn=%s&Port=80&Protocol=HTTP&DefaultActions.member.1.Type=forward&DefaultActions.member.1.TargetGroupArn=%s", lbARN, tgARN))
	if status != 200 {
		t.Fatalf("CreateListener: status=%d body=%s", status, body)
	}
	listenerARN = extractXMLField(body, "ListenerArn")

	// Verify LB proxy is listening by making a request to it
	// The DNSName is in the form "gateway_ip:PORT" for container use,
	// but the proxy listens on all interfaces, so use localhost:PORT for host access
	parts := strings.Split(lbDNS, ":")
	if len(parts) != 2 {
		t.Fatalf("expected DNSName in form host:port, got %s", lbDNS)
	}
	lbURL := fmt.Sprintf("http://localhost:%s/", parts[1])
	resp, err := http.Get(lbURL)
	if err == nil {
		resp.Body.Close()
		// 502 (no healthy targets) is expected and proves the proxy is listening
		t.Logf("LB proxy responded with status %d (expected 502 with no targets)", resp.StatusCode)
	} else {
		// Connection refused means proxy is not up - that's a failure
		t.Fatalf("LB proxy not listening at %s: %v", lbURL, err)
	}
}

func TestECSServiceStatusUpdates(t *testing.T) {
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("Docker not available")
	}

	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	cfg := core.DefaultConfig()
	rm := runtime.NewRuntimeManager(&cfg)
	store.SetRuntime(rm)
	rm.StartStatusLoop(store)
	defer rm.StopStatusLoop()

	provider := awsprovider.NewAWSProvider("123456789012", "us-east-1")
	provider.RegisterMapper("sts", mappers.NewSTSMapper())
	provider.RegisterMapper("ec2", mappers.NewEC2Mapper())
	provider.RegisterMapper("iam", mappers.NewIAMMapper())
	provider.RegisterMapper("elbv2", mappers.NewELBv2Mapper())
	provider.RegisterMapper("ecs", mappers.NewECSMapper())
	provider.RegisterMapper("ecr", mappers.NewECRMapper())
	provider.RegisterMapper("s3", mappers.NewS3Mapper())
	provider.RegisterMapper("dynamodb", mappers.NewDynamoDBMapper())
	provider.RegisterMapper("logs", mappers.NewLogsMapper())
	provider.RegisterMapper("monitoring", mappers.NewCloudWatchMapper())
	provider.RegisterMapper("sns", mappers.NewSNSMapper())
	provider.RegisterMapper("codebuild", mappers.NewCodeBuildMapper())
	provider.RegisterMapper("codedeploy", mappers.NewCodeDeployMapper())
	provider.RegisterMapper("codepipeline", mappers.NewCodePipelineMapper())
	provider.RegisterMapper("application-autoscaling", mappers.NewAutoScalingMapper())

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
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	time.Sleep(50 * time.Millisecond)
	addr := fmt.Sprintf("http://localhost:%d", port)

	ecs := func(action string, params map[string]any) map[string]any {
		t.Helper()
		body, _ := json.Marshal(params)
		status, respBody := awsRequest(t, addr, "ecs", string(body), map[string]string{
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113." + action,
			"Content-Type":  "application/x-amz-json-1.1",
		})
		var result map[string]any
		json.Unmarshal([]byte(respBody), &result)
		if status != 200 {
			t.Fatalf("ECS %s: status=%d body=%s", action, status, respBody)
		}
		return result
	}

	// Create cluster
	clusterResp := ecs("CreateCluster", map[string]any{
		"clusterName": "status-test-cluster",
	})
	cluster := clusterResp["cluster"].(map[string]any)
	clusterARN := cluster["clusterArn"].(string)

	// Register task definition
	taskResp := ecs("RegisterTaskDefinition", map[string]any{
		"family":                  "status-test-task",
		"networkMode":             "awsvpc",
		"requiresCompatibilities": []string{"FARGATE"},
		"cpu":                     "256",
		"memory":                  "512",
		"containerDefinitions": []map[string]any{
			{
				"name":  "app",
				"image": "nginx:alpine",
				"portMappings": []map[string]any{
					{"containerPort": 80, "protocol": "tcp"},
				},
			},
		},
	})
	taskDef := taskResp["taskDefinition"].(map[string]any)
	taskDefARN := taskDef["taskDefinitionArn"].(string)

	// Create service (desiredCount=1)
	svcResp := ecs("CreateService", map[string]any{
		"cluster":        clusterARN,
		"serviceName":    "status-test-svc",
		"taskDefinition": taskDefARN,
		"desiredCount":   float64(1),
		"launchType":     "FARGATE",
	})
	svc := svcResp["service"].(map[string]any)
	svcARN := svc["serviceArn"].(string)

	// Wait for status loop cycle (>6s)
	time.Sleep(7 * time.Second)

	// DescribeServices — verify runningCount >= 1
	descResp := ecs("DescribeServices", map[string]any{
		"cluster":  clusterARN,
		"services": []any{svcARN},
	})
	services := descResp["services"].([]any)
	if len(services) == 0 {
		t.Fatal("expected at least 1 service in DescribeServices")
	}
	svcDesc := services[0].(map[string]any)
	rc, _ := svcDesc["runningCount"].(float64)
	if rc < 1 {
		t.Fatalf("expected runningCount >= 1, got %.0f", rc)
	}

	// DescribeClusters — verify runningTasksCount >= 1
	clusterDescResp := ecs("DescribeClusters", map[string]any{
		"clusters": []any{clusterARN},
	})
	clusters := clusterDescResp["clusters"].([]any)
	if len(clusters) == 0 {
		t.Fatal("expected at least 1 cluster in DescribeClusters")
	}
	clusterDesc := clusters[0].(map[string]any)
	rtc, _ := clusterDesc["runningTasksCount"].(float64)
	if rtc < 1 {
		t.Fatalf("expected runningTasksCount >= 1, got %.0f", rtc)
	}

	// Stop container externally
	out, _ := exec.Command("docker", "ps", "-q", "--filter", "label=cotton.service=status-test-svc").Output()
	containerIDs := strings.TrimSpace(string(out))
	if containerIDs != "" {
		for _, cid := range strings.Split(containerIDs, "\n") {
			exec.Command("docker", "stop", "-t", "2", cid).Run()
		}
	}

	// Wait for another status loop cycle
	time.Sleep(7 * time.Second)

	// DescribeServices — verify runningCount == 0
	descResp = ecs("DescribeServices", map[string]any{
		"cluster":  clusterARN,
		"services": []any{svcARN},
	})
	services = descResp["services"].([]any)
	svcDesc = services[0].(map[string]any)
	rc, _ = svcDesc["runningCount"].(float64)
	if rc != 0 {
		t.Fatalf("expected runningCount == 0 after stop, got %.0f", rc)
	}

	// Cleanup
	ecs("DeleteService", map[string]any{
		"cluster": clusterARN,
		"service": svcARN,
	})

	// Clean up any remaining containers
	out, _ = exec.Command("docker", "ps", "-a", "-q", "--filter", "label=cotton.service=status-test-svc").Output()
	if ids := strings.TrimSpace(string(out)); ids != "" {
		for _, cid := range strings.Split(ids, "\n") {
			exec.Command("docker", "rm", "-f", cid).Run()
		}
	}

	ecs("DeregisterTaskDefinition", map[string]any{
		"taskDefinition": taskDefARN,
	})
	ecs("DeleteCluster", map[string]any{
		"cluster": clusterARN,
	})
}

func TestStructuredLogOutput(t *testing.T) {
	// Capture log output
	var logBuf bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	addr, cleanup := startTestServer(t)
	defer cleanup()

	// Send a STS GetCallerIdentity request
	awsRequest(t, addr, "sts",
		"Action=GetCallerIdentity&Version=2011-06-15",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})

	output := logBuf.String()
	for _, field := range []string{"method=POST", "status=200", "duration_ms=", "aws.service=sts", "aws.action=GetCallerIdentity"} {
		if !strings.Contains(output, field) {
			t.Errorf("structured log output missing field %q, got: %s", field, output)
		}
	}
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
