package rds_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/docdb"
	sdkrds "github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/aws/rds"
	"github.com/jlvoiseux/cotton_cloud/internal/awstest"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type fixture struct {
	rds   *sdkrds.Client
	docdb *docdb.Client
	st    *store.Store
}

func setup(t *testing.T) *fixture {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	f := aws.NewFacade(id)
	f.AddQuery(rds.New(id, st))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	st.Create(model.KindSubnet, "subnet-a", "vpc-1", model.SubnetSpec{VPCID: "vpc-1", AvailabilityZone: "us-east-1a"}, nil)
	st.Create(model.KindSubnet, "subnet-b", "vpc-1", model.SubnetSpec{VPCID: "vpc-1", AvailabilityZone: "us-east-1b"}, nil)
	cfg := awstest.Config(t, srv)
	return &fixture{rds: sdkrds.NewFromConfig(cfg), docdb: docdb.NewFromConfig(cfg), st: st}
}

func code(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func (f *fixture) subnetGroup(t *testing.T, subnets ...string) {
	t.Helper()
	_, err := f.rds.CreateDBSubnetGroup(context.Background(), &sdkrds.CreateDBSubnetGroupInput{
		DBSubnetGroupName: sdkaws.String("db"), DBSubnetGroupDescription: sdkaws.String("d"), SubnetIds: subnets,
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPostgresInstance(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.rds.CreateDBSubnetGroup(ctx, &sdkrds.CreateDBSubnetGroupInput{DBSubnetGroupName: sdkaws.String("x"),
		DBSubnetGroupDescription: sdkaws.String("d"), SubnetIds: []string{"subnet-a"}}); code(err) != "DBSubnetGroupDoesNotCoverEnoughAZs" {
		t.Errorf("one zone: %v", err)
	}
	f.subnetGroup(t, "subnet-a", "subnet-b")

	out, err := f.rds.CreateDBInstance(ctx, &sdkrds.CreateDBInstanceInput{
		DBInstanceIdentifier: sdkaws.String("Game-DB"), Engine: sdkaws.String("postgres"), EngineVersion: sdkaws.String("17"),
		DBInstanceClass: sdkaws.String("db.t4g.micro"), AllocatedStorage: sdkaws.Int32(20), DBName: sdkaws.String("game"),
		MasterUsername: sdkaws.String("app"), MasterUserPassword: sdkaws.String("secret"), DBSubnetGroupName: sdkaws.String("db"),
		Tags: []types.Tag{{Key: sdkaws.String("env"), Value: sdkaws.String("dev")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	db := out.DBInstance
	if *db.DBInstanceIdentifier != "game-db" || *db.DBInstanceStatus != "creating" || db.Endpoint != nil || *db.DBSubnetGroup.VpcId != "vpc-1" {
		t.Errorf("created = %+v", db)
	}
	if len(db.DBSubnetGroup.Subnets) != 2 || *db.DBSubnetGroup.Subnets[1].SubnetAvailabilityZone.Name != "us-east-1b" {
		t.Errorf("subnet group = %+v", db.DBSubnetGroup)
	}

	f.st.UpdateStatus(model.KindDBInstance, "game-db", store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: 1,
		Status: model.DBStatus{Address: "game-db.rds.cotton.internal", Port: 5432, HostPort: 30001}})
	// The provider reads instances by resource id.
	desc, err := f.rds.DescribeDBInstances(ctx, &sdkrds.DescribeDBInstancesInput{Filters: []types.Filter{{Name: sdkaws.String("dbi-resource-id"), Values: []string{*db.DbiResourceId}}}})
	if err != nil || len(desc.DBInstances) != 1 {
		t.Fatalf("by resource id: %+v, %v", desc, err)
	}
	got := desc.DBInstances[0]
	if *got.DBInstanceStatus != "available" || *got.Endpoint.Address != "game-db.rds.cotton.internal" || *got.Endpoint.Port != 5432 ||
		*got.TagList[0].Value != "dev" || *got.DBName != "game" {
		t.Errorf("described = %+v", got)
	}
	if _, err := f.rds.DescribeDBInstances(ctx, &sdkrds.DescribeDBInstancesInput{DBInstanceIdentifier: sdkaws.String("nope")}); code(err) != "DBInstanceNotFound" {
		t.Errorf("missing: %v", err)
	}

	mod, err := f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"),
		BackupRetentionPeriod: sdkaws.Int32(14), DeletionProtection: sdkaws.Bool(true)})
	if err != nil || *mod.DBInstance.BackupRetentionPeriod != 14 || *mod.DBInstance.DBInstanceStatus != "modifying" {
		t.Errorf("modify = %+v, %v", mod, err)
	}
	if _, err := f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"),
		MasterUserPassword: sdkaws.String("x")}); code(err) != aws.NotImplementedCode {
		t.Errorf("password change: %v", err)
	}

	del := &sdkrds.DeleteDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"), SkipFinalSnapshot: sdkaws.Bool(true)}
	if _, err := f.rds.DeleteDBInstance(ctx, del); code(err) != "InvalidParameterCombination" {
		t.Errorf("delete protected: %v", err)
	}
	f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"), DeletionProtection: sdkaws.Bool(false)})
	if _, err := f.rds.DeleteDBInstance(ctx, &sdkrds.DeleteDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db")}); code(err) != aws.NotImplementedCode {
		t.Errorf("final snapshot: %v", err)
	}
	if _, err := f.rds.DeleteDBSubnetGroup(ctx, &sdkrds.DeleteDBSubnetGroupInput{DBSubnetGroupName: sdkaws.String("db")}); code(err) != "InvalidDBSubnetGroupStateFault" {
		t.Errorf("subnet group in use: %v", err)
	}
	gone, err := f.rds.DeleteDBInstance(ctx, del)
	if err != nil || *gone.DBInstance.DBInstanceStatus != "deleting" {
		t.Errorf("delete = %+v, %v", gone, err)
	}
	if _, err := f.rds.CreateDBInstance(ctx, &sdkrds.CreateDBInstanceInput{DBInstanceIdentifier: sdkaws.String("m"), Engine: sdkaws.String("mysql"),
		DBInstanceClass: sdkaws.String("db.t4g.micro")}); code(err) != aws.NotImplementedCode {
		t.Errorf("mysql: %v", err)
	}
}

func TestDocDBCluster(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.subnetGroup(t, "subnet-a", "subnet-b")
	c, err := f.docdb.CreateDBCluster(ctx, &docdb.CreateDBClusterInput{
		DBClusterIdentifier: sdkaws.String("docs"), Engine: sdkaws.String("docdb"), MasterUsername: sdkaws.String("app"),
		MasterUserPassword: sdkaws.String("secret"), DBSubnetGroupName: sdkaws.String("db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if *c.DBCluster.Port != 27017 || *c.DBCluster.EngineVersion != "5.0.0" || len(c.DBCluster.AvailabilityZones) != 2 {
		t.Errorf("cluster = %+v", c.DBCluster)
	}
	if _, err := f.docdb.CreateDBInstance(ctx, &docdb.CreateDBInstanceInput{DBInstanceIdentifier: sdkaws.String("docs-0"),
		DBClusterIdentifier: sdkaws.String("docs"), Engine: sdkaws.String("docdb"), DBInstanceClass: sdkaws.String("db.t4g.medium")}); err != nil {
		t.Fatal(err)
	}
	f.st.UpdateStatus(model.KindDBCluster, "docs", store.StatusUpdate{Phase: store.PhaseActive, ObservedGeneration: 1,
		Status: model.DBStatus{Address: "docs.docdb.cotton.internal", Port: 27017}})
	d, err := f.docdb.DescribeDBClusters(ctx, &docdb.DescribeDBClustersInput{DBClusterIdentifier: sdkaws.String("docs")})
	if err != nil {
		t.Fatal(err)
	}
	got := d.DBClusters[0]
	if *got.Status != "available" || *got.Endpoint != "docs.docdb.cotton.internal" || len(got.DBClusterMembers) != 1 || !*got.DBClusterMembers[0].IsClusterWriter {
		t.Errorf("described = %+v", got)
	}
	if _, err := f.docdb.DeleteDBCluster(ctx, &docdb.DeleteDBClusterInput{DBClusterIdentifier: sdkaws.String("docs"), SkipFinalSnapshot: sdkaws.Bool(true)}); code(err) != "InvalidDBClusterStateFault" {
		t.Errorf("delete with members: %v", err)
	}
	g, err := f.docdb.DescribeGlobalClusters(ctx, &docdb.DescribeGlobalClustersInput{})
	if err != nil || len(g.GlobalClusters) != 0 {
		t.Errorf("global clusters = %+v, %v", g, err)
	}
	tags, err := f.docdb.ListTagsForResource(ctx, &docdb.ListTagsForResourceInput{ResourceName: got.DBClusterArn})
	if err != nil || len(tags.TagList) != 0 {
		t.Errorf("tags = %+v, %v", tags, err)
	}
}
