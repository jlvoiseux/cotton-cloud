package elasticache_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkec "github.com/aws/aws-sdk-go-v2/service/elasticache"
	"github.com/aws/aws-sdk-go-v2/service/elasticache/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/elasticache"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func code(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func TestReplicationGroup(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	f := aws.NewFacade()
	f.AddQuery(elasticache.New(id, st))
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := sdkec.NewFromConfig(awstest.Config(t, srv))
	ctx := context.Background()
	st.Create(model.KindSubnet, "subnet-a", "vpc-1", model.SubnetSpec{VPCID: "vpc-1", AvailabilityZone: "us-east-1a"}, nil)

	if _, err := c.CreateCacheSubnetGroup(ctx, &sdkec.CreateCacheSubnetGroupInput{CacheSubnetGroupName: sdkaws.String("cache"),
		CacheSubnetGroupDescription: sdkaws.String("d"), SubnetIds: []string{"subnet-a"}}); err != nil {
		t.Fatal(err)
	}
	g, err := c.CreateReplicationGroup(ctx, &sdkec.CreateReplicationGroupInput{
		ReplicationGroupId: sdkaws.String("game-cache"), ReplicationGroupDescription: sdkaws.String("cache"),
		Engine: sdkaws.String("valkey"), EngineVersion: sdkaws.String("8.0"), CacheNodeType: sdkaws.String("cache.t4g.micro"),
		NumCacheClusters: sdkaws.Int32(2), AutomaticFailoverEnabled: sdkaws.Bool(true), CacheSubnetGroupName: sdkaws.String("cache"),
		Tags: []types.Tag{{Key: sdkaws.String("env"), Value: sdkaws.String("dev")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if *g.ReplicationGroup.Status != "creating" || len(g.ReplicationGroup.MemberClusters) != 2 || g.ReplicationGroup.AutomaticFailover != types.AutomaticFailoverStatusEnabled {
		t.Errorf("created = %+v", g.ReplicationGroup)
	}
	st.UpdateStatus(model.KindCacheReplicationGroup, "game-cache", store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: 1,
		Status: model.DBStatus{Address: "game-cache.cache.cotton.internal", Port: 6379}})
	d, err := c.DescribeReplicationGroups(ctx, &sdkec.DescribeReplicationGroupsInput{ReplicationGroupId: sdkaws.String("game-cache")})
	if err != nil {
		t.Fatal(err)
	}
	rg := d.ReplicationGroups[0]
	if *rg.Status != "available" || *rg.NodeGroups[0].PrimaryEndpoint.Address != "game-cache.cache.cotton.internal" || len(rg.NodeGroups[0].NodeGroupMembers) != 2 {
		t.Errorf("described = %+v", rg)
	}
	cc, err := c.DescribeCacheClusters(ctx, &sdkec.DescribeCacheClustersInput{CacheClusterId: sdkaws.String("game-cache-001"), ShowCacheNodeInfo: sdkaws.Bool(true)})
	if err != nil || *cc.CacheClusters[0].EngineVersion != "8.0" || *cc.CacheClusters[0].CacheNodes[0].Endpoint.Port != 6379 || *cc.CacheClusters[0].CacheSubnetGroupName != "cache" {
		t.Errorf("cache cluster = %+v, %v", cc, err)
	}
	groups := func() string {
		out, err := c.DescribeCacheClusters(ctx, &sdkec.DescribeCacheClustersInput{CacheClusterId: sdkaws.String("game-cache-001")})
		if err != nil || len(out.CacheClusters[0].SecurityGroups) != 1 {
			t.Fatalf("security groups: %+v, %v", out, err)
		}
		return *out.CacheClusters[0].SecurityGroups[0].SecurityGroupId
	}
	if got := groups(); got != "sg-1" {
		t.Errorf("no group named: %s, want the VPC's default one", got)
	}
	st.Create(model.KindSecurityGroup, "sg-cache", "vpc-1", model.SecurityGroupSpec{Name: "cache", VPCID: "vpc-1"}, nil)
	if _, err := c.ModifyReplicationGroup(ctx, &sdkec.ModifyReplicationGroupInput{ReplicationGroupId: sdkaws.String("game-cache"), SecurityGroupIds: []string{"sg-none"}}); code(err) != "InvalidParameterValue" {
		t.Errorf("missing group: %v", err)
	}
	if _, err := c.ModifyReplicationGroup(ctx, &sdkec.ModifyReplicationGroupInput{ReplicationGroupId: sdkaws.String("game-cache"), SecurityGroupIds: []string{"sg-cache"}}); err != nil || groups() != "sg-cache" {
		t.Errorf("modified: %s, %v", groups(), err)
	}
	tags, err := c.ListTagsForResource(ctx, &sdkec.ListTagsForResourceInput{ResourceName: rg.ARN})
	if err != nil || len(tags.TagList) != 1 {
		t.Errorf("tags = %+v, %v", tags, err)
	}
	if _, err := c.DeleteCacheSubnetGroup(ctx, &sdkec.DeleteCacheSubnetGroupInput{CacheSubnetGroupName: sdkaws.String("cache")}); code(err) != "CacheSubnetGroupInUse" {
		t.Errorf("subnet group in use: %v", err)
	}
	if _, err := c.CreateReplicationGroup(ctx, &sdkec.CreateReplicationGroupInput{ReplicationGroupId: sdkaws.String("x"),
		ReplicationGroupDescription: sdkaws.String("x"), CacheSubnetGroupName: sdkaws.String("cache"), TransitEncryptionEnabled: sdkaws.Bool(true)}); code(err) != aws.NotImplementedCode {
		t.Errorf("transit encryption: %v", err)
	}
	del, err := c.DeleteReplicationGroup(ctx, &sdkec.DeleteReplicationGroupInput{ReplicationGroupId: sdkaws.String("game-cache")})
	if err != nil || *del.ReplicationGroup.Status != "deleting" {
		t.Errorf("delete = %+v, %v", del, err)
	}
}
