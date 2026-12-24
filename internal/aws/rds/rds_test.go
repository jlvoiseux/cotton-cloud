package rds_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/docdb"
	sdkrds "github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/rds/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/rds"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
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
	f := aws.NewFacade()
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
		MasterUserPassword: sdkaws.String("x")}); code(err) != "InvalidParameterValue" {
		t.Errorf("short password: %v", err)
	}
	// What the AWS provider sends after a restore: the version it has, and
	// its password.
	if _, err := f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"),
		EngineVersion: sdkaws.String("17"), MasterUserPassword: sdkaws.String("another-secret")}); err != nil {
		t.Errorf("password change: %v", err)
	}
	o, _ := f.st.Get(model.KindDBInstance, "game-db")
	var changed model.DBInstanceSpec
	o.DecodeSpec(&changed)
	if changed.MasterPassword != "another-secret" || len(changed.PasswordHistory) != 1 || changed.PasswordHistory[0] != "secret" {
		t.Errorf("password = %q, history %v", changed.MasterPassword, changed.PasswordHistory)
	}
	if _, err := f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"),
		EngineVersion: sdkaws.String("16")}); code(err) != aws.NotImplementedCode {
		t.Errorf("version change: %v", err)
	}

	del := &sdkrds.DeleteDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"), SkipFinalSnapshot: sdkaws.Bool(true)}
	if _, err := f.rds.DeleteDBInstance(ctx, del); code(err) != "InvalidParameterCombination" {
		t.Errorf("delete protected: %v", err)
	}
	f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db"), DeletionProtection: sdkaws.Bool(false)})
	if _, err := f.rds.DeleteDBInstance(ctx, &sdkrds.DeleteDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game-db")}); code(err) != "InvalidParameterCombination" {
		t.Errorf("final snapshot without a name: %v", err)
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

func TestSnapshots(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.subnetGroup(t, "subnet-a", "subnet-b")
	f.rds.CreateDBInstance(ctx, &sdkrds.CreateDBInstanceInput{
		DBInstanceIdentifier: sdkaws.String("prod-db"), Engine: sdkaws.String("postgres"), EngineVersion: sdkaws.String("17"),
		DBInstanceClass: sdkaws.String("db.t4g.small"), AllocatedStorage: sdkaws.Int32(20), DBName: sdkaws.String("game"),
		MasterUsername: sdkaws.String("app"), MasterUserPassword: sdkaws.String("secret"), DBSubnetGroupName: sdkaws.String("db"),
		StorageEncrypted: sdkaws.Bool(true),
	})
	snap, err := f.rds.CreateDBSnapshot(ctx, &sdkrds.CreateDBSnapshotInput{DBInstanceIdentifier: sdkaws.String("prod-db"), DBSnapshotIdentifier: sdkaws.String("nightly")})
	if err != nil || *snap.DBSnapshot.Status != "creating" || *snap.DBSnapshot.DBSnapshotArn != "arn:aws:rds:us-east-1:123456789012:snapshot:nightly" {
		t.Fatalf("create %+v %v", snap, err)
	}
	if _, err := f.rds.CreateDBSnapshot(ctx, &sdkrds.CreateDBSnapshotInput{DBInstanceIdentifier: sdkaws.String("prod-db"), DBSnapshotIdentifier: sdkaws.String("nightly")}); code(err) != "DBSnapshotAlreadyExists" {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := f.rds.RestoreDBInstanceFromDBSnapshot(ctx, &sdkrds.RestoreDBInstanceFromDBSnapshotInput{
		DBInstanceIdentifier: sdkaws.String("dev-db"), DBSnapshotIdentifier: sdkaws.String("nightly")}); code(err) != "InvalidDBSnapshotState" {
		t.Errorf("restore before available: %v", err)
	}
	f.st.UpdateStatus(model.KindDBSnapshot, "nightly", store.StatusUpdate{Phase: store.PhaseActive, Status: model.DBSnapshotStatus{File: "/x.sql"}})
	desc, err := f.rds.DescribeDBSnapshots(ctx, &sdkrds.DescribeDBSnapshotsInput{DBInstanceIdentifier: sdkaws.String("prod-db")})
	if err != nil || len(desc.DBSnapshots) != 1 || *desc.DBSnapshots[0].Status != "available" || *desc.DBSnapshots[0].SnapshotType != "manual" {
		t.Fatalf("describe %+v %v", desc, err)
	}
	restored, err := f.rds.RestoreDBInstanceFromDBSnapshot(ctx, &sdkrds.RestoreDBInstanceFromDBSnapshotInput{
		DBInstanceIdentifier: sdkaws.String("dev-db"), DBSnapshotIdentifier: snap.DBSnapshot.DBSnapshotArn, DBInstanceClass: sdkaws.String("db.t4g.micro")})
	if err != nil {
		t.Fatal(err)
	}
	if db := restored.DBInstance; *db.DBInstanceClass != "db.t4g.micro" || *db.MasterUsername != "app" || *db.DBName != "game" ||
		!*db.StorageEncrypted {
		t.Errorf("restored %+v", db)
	}
	o, _ := f.st.Get(model.KindDBInstance, "dev-db")
	var spec model.DBInstanceSpec
	o.DecodeSpec(&spec)
	if spec.RestoreFrom != "nightly" || spec.MasterPassword != "secret" {
		t.Errorf("restore spec %+v", spec)
	}

	// A final snapshot on delete.
	if _, err := f.rds.DeleteDBInstance(ctx, &sdkrds.DeleteDBInstanceInput{DBInstanceIdentifier: sdkaws.String("prod-db"),
		FinalDBSnapshotIdentifier: sdkaws.String("prod-db-final")}); err != nil {
		t.Fatal(err)
	}
	o, _ = f.st.Get(model.KindDBInstance, "prod-db")
	o.DecodeSpec(&spec)
	if !o.Deleting || spec.FinalSnapshot != "prod-db-final" {
		t.Errorf("final snapshot not recorded: %+v", spec)
	}
	if _, err := f.st.Get(model.KindDBSnapshot, "prod-db-final"); err != nil {
		t.Error(err)
	}
	if _, err := f.rds.DeleteDBSnapshot(ctx, &sdkrds.DeleteDBSnapshotInput{DBSnapshotIdentifier: sdkaws.String("nightly")}); err != nil {
		t.Error(err)
	}
	if o, _ := f.st.Get(model.KindDBSnapshot, "nightly"); !o.Deleting {
		t.Error("snapshot not deleting")
	}
}

func TestClusterSnapshots(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.subnetGroup(t, "subnet-a", "subnet-b")
	if _, err := f.docdb.CreateDBCluster(ctx, &docdb.CreateDBClusterInput{DBClusterIdentifier: sdkaws.String("horde"), Engine: sdkaws.String("docdb"),
		MasterUsername: sdkaws.String("horde"), MasterUserPassword: sdkaws.String("pw"), DBSubnetGroupName: sdkaws.String("db")}); err != nil {
		t.Fatal(err)
	}
	// The snapshot keeps the password at the time.
	if _, err := f.docdb.ModifyDBCluster(ctx, &docdb.ModifyDBClusterInput{DBClusterIdentifier: sdkaws.String("horde"),
		EngineVersion: sdkaws.String("5.0.0"), MasterUserPassword: sdkaws.String("rotated-password")}); err != nil {
		t.Errorf("modify cluster password: %v", err)
	}
	if o, _ := f.st.Get(model.KindDBCluster, "horde"); !strings.Contains(string(o.Spec), `"passwordHistory":["pw"]`) {
		t.Errorf("cluster spec = %s", o.Spec)
	}
	if _, err := f.docdb.CreateDBClusterSnapshot(ctx, &docdb.CreateDBClusterSnapshotInput{DBClusterIdentifier: sdkaws.String("horde"),
		DBClusterSnapshotIdentifier: sdkaws.String("before-upgrade")}); err != nil {
		t.Fatal(err)
	}
	f.st.UpdateStatus(model.KindDBClusterSnapshot, "before-upgrade", store.StatusUpdate{Phase: store.PhaseActive})
	out, err := f.docdb.DescribeDBClusterSnapshots(ctx, &docdb.DescribeDBClusterSnapshotsInput{DBClusterIdentifier: sdkaws.String("horde")})
	if err != nil || len(out.DBClusterSnapshots) != 1 || *out.DBClusterSnapshots[0].Status != "available" {
		t.Fatalf("describe %+v %v", out, err)
	}
	if _, err := f.docdb.RestoreDBClusterFromSnapshot(ctx, &docdb.RestoreDBClusterFromSnapshotInput{DBClusterIdentifier: sdkaws.String("horde-copy"),
		SnapshotIdentifier: sdkaws.String("before-upgrade"), Engine: sdkaws.String("docdb")}); err != nil {
		t.Fatal(err)
	}
	o, _ := f.st.Get(model.KindDBCluster, "horde-copy")
	var spec model.DBClusterSpec
	o.DecodeSpec(&spec)
	if spec.RestoreFrom != "before-upgrade" || spec.MasterPassword != "rotated-password" || spec.SubnetGroup != "db" {
		t.Errorf("restored %+v", spec)
	}
	if _, err := f.docdb.DeleteDBCluster(ctx, &docdb.DeleteDBClusterInput{DBClusterIdentifier: sdkaws.String("horde"),
		FinalDBSnapshotIdentifier: sdkaws.String("horde-final")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Get(model.KindDBClusterSnapshot, "horde-final"); err != nil {
		t.Error(err)
	}
}

// What cannot run is refused when it is asked for, and a seed is what the
// tag said at creation.
func TestCreateChecks(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.subnetGroup(t, "subnet-a", "subnet-b")
	create := func(id string, tags ...types.Tag) error {
		_, err := f.rds.CreateDBInstance(ctx, &sdkrds.CreateDBInstanceInput{
			DBInstanceIdentifier: &id, Engine: sdkaws.String("postgres"), DBInstanceClass: sdkaws.String("db.t4g.small"),
			AllocatedStorage: sdkaws.Int32(20), MasterUsername: sdkaws.String("app"), MasterUserPassword: sdkaws.String("secret"),
			DBSubnetGroupName: sdkaws.String("db"), Tags: tags})
		return err
	}
	tag := func(k, v string) types.Tag { return types.Tag{Key: &k, Value: &v} }
	if err := create("bad", tag(model.TagMemory, "lots")); code(err) != "InvalidParameterValue" {
		t.Errorf("bad memory tag: %v", err)
	}
	if err := create("game", tag(model.TagSeed, "fixture.sql")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.rds.AddTagsToResource(ctx, &sdkrds.AddTagsToResourceInput{ResourceName: sdkaws.String("arn:aws:rds:us-east-1:123456789012:db:game"),
		Tags: []types.Tag{tag(model.TagSeed, "other.sql")}}); err != nil {
		t.Fatal(err)
	}
	o, _ := f.st.Get(model.KindDBInstance, "game")
	var spec model.DBInstanceSpec
	o.DecodeSpec(&spec)
	if spec.Seed != "fixture.sql" {
		t.Errorf("seed %q", spec.Seed)
	}
	if _, err := f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game"),
		DBInstanceClass: sdkaws.String("db.z9.huge")}); code(err) != "InvalidParameterValue" {
		t.Errorf("unknown class: %v", err)
	}
	del := &sdkrds.DeleteDBInstanceInput{DBInstanceIdentifier: sdkaws.String("game"), SkipFinalSnapshot: sdkaws.Bool(true)}
	if _, err := f.rds.DeleteDBInstance(ctx, del); err != nil {
		t.Fatal(err)
	}
	if _, err := f.rds.DeleteDBInstance(ctx, del); code(err) != "InvalidDBInstanceState" {
		t.Errorf("second delete: %v", err)
	}
}

// An RDS instance in a subnet group with a cluster's name is not a member.
func TestClusterMembers(t *testing.T) {
	f := setup(t)
	f.st.Create(model.KindDBInstance, "game", "shared", model.DBInstanceSpec{SubnetGroup: "shared"}, nil)
	f.st.Create(model.KindDBInstance, "docs-0", "shared", model.DBInstanceSpec{Cluster: "shared"}, nil)
	members, err := rds.ClusterMembers(f.st, "shared")
	if err != nil || len(members) != 1 || members[0].ID != "docs-0" {
		t.Errorf("members %v, %v", members, err)
	}
}

// Databases have the groups they name, in their own VPC, or the VPC's
// default one; DocumentDB instances have their cluster's.
func TestSecurityGroups(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.subnetGroup(t, "subnet-a", "subnet-b")
	f.st.Create(model.KindSecurityGroup, "sg-db", "vpc-1", model.SecurityGroupSpec{Name: "db", VPCID: "vpc-1"}, nil)
	f.st.Create(model.KindSecurityGroup, "sg-far", "vpc-2", model.SecurityGroupSpec{Name: "db", VPCID: "vpc-2"}, nil)
	create := func(id string, groups ...string) (*sdkrds.CreateDBInstanceOutput, error) {
		return f.rds.CreateDBInstance(ctx, &sdkrds.CreateDBInstanceInput{DBInstanceIdentifier: &id, Engine: sdkaws.String("postgres"),
			DBInstanceClass: sdkaws.String("db.t4g.micro"), AllocatedStorage: sdkaws.Int32(20), MasterUsername: sdkaws.String("app"),
			MasterUserPassword: sdkaws.String("secret"), DBSubnetGroupName: sdkaws.String("db"), VpcSecurityGroupIds: groups})
	}
	for _, bad := range []string{"sg-none", "sg-far"} {
		if _, err := create("bad", bad); code(err) != "InvalidParameterValue" {
			t.Errorf("group %s: %v", bad, err)
		}
	}
	only := func(what string, got []types.VpcSecurityGroupMembership, want string) {
		t.Helper()
		if len(got) != 1 || *got[0].VpcSecurityGroupId != want || *got[0].Status != "active" {
			t.Errorf("%s: groups %+v, want %s", what, got, want)
		}
	}
	db, err := create("pg")
	if err != nil {
		t.Fatal(err)
	}
	only("none named", db.DBInstance.VpcSecurityGroups, "sg-1")
	mod, err := f.rds.ModifyDBInstance(ctx, &sdkrds.ModifyDBInstanceInput{DBInstanceIdentifier: sdkaws.String("pg"), VpcSecurityGroupIds: []string{"sg-db"}})
	if err != nil {
		t.Fatal(err)
	}
	only("modified", mod.DBInstance.VpcSecurityGroups, "sg-db")
	if user, _ := aws.SecurityGroupUser(f.st, "sg-db"); user != "pg" {
		t.Errorf("sg-db is used by %q, want pg", user)
	}

	if _, err := f.docdb.CreateDBCluster(ctx, &docdb.CreateDBClusterInput{DBClusterIdentifier: sdkaws.String("docs"), Engine: sdkaws.String("docdb"),
		MasterUsername: sdkaws.String("app"), MasterUserPassword: sdkaws.String("secret"), DBSubnetGroupName: sdkaws.String("db")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.docdb.CreateDBInstance(ctx, &docdb.CreateDBInstanceInput{DBInstanceIdentifier: sdkaws.String("docs-0"),
		DBClusterIdentifier: sdkaws.String("docs"), Engine: sdkaws.String("docdb"), DBInstanceClass: sdkaws.String("db.t4g.medium")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.docdb.ModifyDBCluster(ctx, &docdb.ModifyDBClusterInput{DBClusterIdentifier: sdkaws.String("docs"), VpcSecurityGroupIds: []string{"sg-db"}}); err != nil {
		t.Fatal(err)
	}
	member, err := f.rds.DescribeDBInstances(ctx, &sdkrds.DescribeDBInstancesInput{DBInstanceIdentifier: sdkaws.String("docs-0")})
	if err != nil {
		t.Fatal(err)
	}
	only("DocumentDB instance", member.DBInstances[0].VpcSecurityGroups, "sg-db")
}
