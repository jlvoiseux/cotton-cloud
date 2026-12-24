package eks_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/eks/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/eks"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

type fixture struct {
	c       *sdkeks.Client
	st      *store.Store
	subnets []string
}

func setup(t *testing.T) *fixture {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	f := aws.NewFacade()
	f.AddRest(eks.New(id, st))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	st.Create(model.KindVPC, "vpc-1", "", model.VPCSpec{}, nil)
	st.Create(model.KindSubnet, "subnet-a", "vpc-1", model.SubnetSpec{VPCID: "vpc-1", AvailabilityZone: "us-east-1a"}, nil)
	st.Create(model.KindSubnet, "subnet-b", "vpc-1", model.SubnetSpec{VPCID: "vpc-1", AvailabilityZone: "us-east-1b"}, nil)
	return &fixture{c: sdkeks.NewFromConfig(awstest.Config(t, srv)), st: st, subnets: []string{"subnet-a", "subnet-b"}}
}

func code(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func (f *fixture) create(t *testing.T, name string) *types.Cluster {
	out, err := f.c.CreateCluster(context.Background(), &sdkeks.CreateClusterInput{
		Name:               sdkaws.String(name),
		RoleArn:            sdkaws.String("arn:aws:iam::123456789012:role/eks"),
		Version:            sdkaws.String("1.33"),
		ResourcesVpcConfig: &types.VpcConfigRequest{SubnetIds: f.subnets},
		Tags:               map[string]string{"env": "dev"},
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}
	return out.Cluster
}

func TestClusterLifecycle(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	c := f.create(t, "dev")
	if c.Status != types.ClusterStatusCreating || *c.ResourcesVpcConfig.VpcId != "vpc-1" || *c.Arn != "arn:aws:eks:us-east-1:123456789012:cluster/dev" {
		t.Errorf("created = %+v", c)
	}
	if c.Endpoint != nil {
		t.Error("endpoint reported before the cluster exists")
	}

	// The reconciler converges.
	f.st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: 1,
		Status: model.EKSClusterStatus{Endpoint: "https://127.0.0.1:6443", CAData: "Q0E="}})
	out, err := f.c.DescribeCluster(ctx, &sdkeks.DescribeClusterInput{Name: sdkaws.String("dev")})
	if err != nil {
		t.Fatal(err)
	}
	if out.Cluster.Status != types.ClusterStatusActive || *out.Cluster.Endpoint != "https://127.0.0.1:6443" || *out.Cluster.CertificateAuthority.Data != "Q0E=" {
		t.Errorf("described = %+v", out.Cluster)
	}

	tags, err := f.c.ListTagsForResource(ctx, &sdkeks.ListTagsForResourceInput{ResourceArn: c.Arn})
	if err != nil || tags.Tags["env"] != "dev" {
		t.Errorf("tags = %v, %v", tags, err)
	}

	up, err := f.c.UpdateClusterConfig(ctx, &sdkeks.UpdateClusterConfigInput{Name: sdkaws.String("dev"), Logging: &types.Logging{
		ClusterLogging: []types.LogSetup{{Types: []types.LogType{types.LogTypeApi}, Enabled: sdkaws.Bool(true)}}}})
	if err != nil || up.Update.Status != types.UpdateStatusSuccessful {
		t.Errorf("update = %+v, %v", up, err)
	}
	// Nothing is left to do on a cluster that is stopped.
	o, _ := f.st.Get(model.KindEKSCluster, "dev")
	f.st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseStopped, ObservedGeneration: o.Generation})
	du, err := f.c.DescribeUpdate(ctx, &sdkeks.DescribeUpdateInput{Name: sdkaws.String("dev"), UpdateId: up.Update.Id})
	if err != nil || du.Update.Status != types.UpdateStatusSuccessful {
		t.Errorf("update of a stopped cluster = %+v, %v", du, err)
	}

	if _, err := f.c.DeleteCluster(ctx, &sdkeks.DeleteClusterInput{Name: sdkaws.String("dev")}); err != nil {
		t.Fatal(err)
	}
	out, _ = f.c.DescribeCluster(ctx, &sdkeks.DescribeClusterInput{Name: sdkaws.String("dev")})
	if out.Cluster.Status != types.ClusterStatusDeleting {
		t.Errorf("status after delete = %s", out.Cluster.Status)
	}
}

func TestCreateClusterValidation(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.create(t, "dev")
	if _, err := f.c.CreateCluster(ctx, &sdkeks.CreateClusterInput{Name: sdkaws.String("dev"), RoleArn: sdkaws.String("r"), ResourcesVpcConfig: &types.VpcConfigRequest{SubnetIds: f.subnets}}); code(err) != "ResourceInUseException" {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := f.c.CreateCluster(ctx, &sdkeks.CreateClusterInput{Name: sdkaws.String("x"), RoleArn: sdkaws.String("r"), ResourcesVpcConfig: &types.VpcConfigRequest{SubnetIds: f.subnets[:1]}}); code(err) != "InvalidParameterException" {
		t.Errorf("one zone: %v", err)
	}
	if _, err := f.c.CreateCluster(ctx, &sdkeks.CreateClusterInput{Name: sdkaws.String("x"), RoleArn: sdkaws.String("r"), Version: sdkaws.String("1.20"), ResourcesVpcConfig: &types.VpcConfigRequest{SubnetIds: f.subnets}}); code(err) != "InvalidParameterException" {
		t.Errorf("unsupported version: %v", err)
	}
	if _, err := f.c.CreateCluster(ctx, &sdkeks.CreateClusterInput{Name: sdkaws.String("x"), RoleArn: sdkaws.String("r"), ResourcesVpcConfig: &types.VpcConfigRequest{SubnetIds: f.subnets},
		EncryptionConfig: []types.EncryptionConfig{{Resources: []string{"secrets"}}}}); code(err) != aws.NotImplementedCode {
		t.Errorf("encryption config: %v", err)
	}
	if _, err := f.c.DescribeCluster(ctx, &sdkeks.DescribeClusterInput{Name: sdkaws.String("missing")}); code(err) != "ResourceNotFoundException" {
		t.Errorf("missing: %v", err)
	}
}

func TestClusterLimits(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	vpc := &types.VpcConfigRequest{SubnetIds: f.subnets}
	if _, err := f.c.CreateCluster(ctx, &sdkeks.CreateClusterInput{Name: sdkaws.String("Dev_1"), RoleArn: sdkaws.String("r"), ResourcesVpcConfig: vpc}); code(err) != "InvalidParameterException" {
		t.Errorf("name that is not a DNS label: %v", err)
	}
	if _, err := f.c.CreateCluster(ctx, &sdkeks.CreateClusterInput{Name: sdkaws.String("x"), RoleArn: sdkaws.String("r"), ResourcesVpcConfig: vpc,
		KubernetesNetworkConfig: &types.KubernetesNetworkConfigRequest{ServiceIpv4Cidr: sdkaws.String("10.100.0.0/16")}}); code(err) != aws.NotImplementedCode {
		t.Errorf("service CIDR: %v", err)
	}
	c := f.create(t, "dev")
	out, _ := f.c.DescribeCluster(ctx, &sdkeks.DescribeClusterInput{Name: sdkaws.String("dev")})
	if *out.Cluster.KubernetesNetworkConfig.ServiceIpv4Cidr != "10.43.0.0/16" {
		t.Errorf("service CIDR = %s", *out.Cluster.KubernetesNetworkConfig.ServiceIpv4Cidr)
	}
	if _, err := f.c.UpdateClusterConfig(ctx, &sdkeks.UpdateClusterConfigInput{Name: sdkaws.String("dev"),
		ResourcesVpcConfig: &types.VpcConfigRequest{EndpointPrivateAccess: sdkaws.Bool(true)}}); code(err) != aws.NotImplementedCode {
		t.Errorf("endpoint access update: %v", err)
	}

	// Cotton Cloud's tags are read at create only.
	if _, err := f.c.TagResource(ctx, &sdkeks.TagResourceInput{ResourceArn: c.Arn, Tags: map[string]string{model.TagSingleNode: "true"}}); code(err) != "InvalidParameterException" {
		t.Errorf("adding a Cotton Cloud tag: %v", err)
	}
	if _, err := f.c.TagResource(ctx, &sdkeks.TagResourceInput{ResourceArn: c.Arn, Tags: map[string]string{"team": "a"}}); err != nil {
		t.Errorf("adding a tag: %v", err)
	}
}

// EKS makes a security group with each cluster; one of an older Cotton
// Cloud gets it when the service starts.
func TestClusterSecurityGroup(t *testing.T) {
	f := setup(t)
	id := *f.create(t, "dev").ResourcesVpcConfig.ClusterSecurityGroupId
	require := func(when string) {
		t.Helper()
		o, err := f.st.Get(model.KindSecurityGroup, id)
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		var g model.SecurityGroupSpec
		o.DecodeSpec(&g)
		if g.VPCID != "vpc-1" || len(g.Rules) != 2 || g.Rules[0].GroupID != id || o.Tags["kubernetes.io/cluster/dev"] != "owned" {
			t.Errorf("%s: %+v, tags %v", when, g, o.Tags)
		}
	}
	require("created")
	f.st.Remove(model.KindSecurityGroup, id)
	eks.New(aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}, f.st)
	require("after a start")

	_, err := f.c.CreateCluster(context.Background(), &sdkeks.CreateClusterInput{Name: sdkaws.String("other"), RoleArn: sdkaws.String("arn:aws:iam::123456789012:role/eks"),
		ResourcesVpcConfig: &types.VpcConfigRequest{SubnetIds: f.subnets, SecurityGroupIds: []string{"sg-none"}}})
	if code(err) != "InvalidParameterException" {
		t.Errorf("missing group: %v", err)
	}

	// It goes with the cluster, unless another group's rule names it.
	f.st.Create(model.KindSecurityGroup, "sg-db", "vpc-1", model.SecurityGroupSpec{Rules: []model.SecurityGroupRule{{GroupID: id}}}, nil)
	aws.RemoveClusterSecurityGroup(f.st, id)
	require("still named")
	f.st.Remove(model.KindSecurityGroup, "sg-db")
	if err := aws.RemoveClusterSecurityGroup(f.st, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Get(model.KindSecurityGroup, id); err == nil {
		t.Error("the group outlived its cluster")
	}
}
