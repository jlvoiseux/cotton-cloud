package rds

import (
	"context"
	"encoding/xml"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/databases"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type xmlClusterMember struct {
	DBInstanceIdentifier          string
	IsClusterWriter               bool
	DBClusterParameterGroupStatus string
	PromotionTier                 int
}

type xmlDBCluster struct {
	AvailabilityZones            []string `xml:"AvailabilityZones>AvailabilityZone"`
	BackupRetentionPeriod        int
	DBClusterIdentifier          string
	DBClusterParameterGroup      string
	DBSubnetGroup                string
	Status                       string
	EarliestRestorableTime       string
	Endpoint                     string `xml:",omitempty"`
	ReaderEndpoint               string `xml:",omitempty"`
	MultiAZ                      bool
	Engine                       string
	EngineVersion                string
	LatestRestorableTime         string
	Port                         int
	MasterUsername               string
	PreferredBackupWindow        string
	PreferredMaintenanceWindow   string
	DBClusterMembers             []xmlClusterMember `xml:"DBClusterMembers>DBClusterMember"`
	VpcSecurityGroups            []xmlSGMembership  `xml:"VpcSecurityGroups>VpcSecurityGroupMembership"`
	HostedZoneId                 string
	StorageEncrypted             bool
	KmsKeyId                     string `xml:",omitempty"`
	DbClusterResourceId          string
	DBClusterArn                 string
	AssociatedRoles              []struct{} `xml:"AssociatedRoles>DBClusterRole"`
	ClusterCreateTime            string
	EnabledCloudwatchLogsExports []string `xml:"EnabledCloudwatchLogsExports>member"`
	DeletionProtection           bool
	StorageType                  string   `xml:",omitempty"`
	TagList                      []xmlTag `xml:"TagList>Tag"`
}

func (s *service) cluster(o *store.Object) xmlDBCluster {
	var spec model.DBClusterSpec
	o.DecodeSpec(&spec)
	var status model.DBStatus
	o.DecodeStatus(&status)
	now := time.Now().UTC().Format(time.RFC3339)
	x := xmlDBCluster{
		AvailabilityZones:            spec.AvailabilityZones,
		BackupRetentionPeriod:        spec.BackupRetention,
		DBClusterIdentifier:          o.ID,
		DBClusterParameterGroup:      spec.ParameterGroup,
		DBSubnetGroup:                spec.SubnetGroup,
		Status:                       dbStatus(o),
		EarliestRestorableTime:       spec.CreatedAt,
		Engine:                       spec.Engine,
		EngineVersion:                spec.EngineVersion,
		LatestRestorableTime:         now,
		Port:                         spec.Port,
		MasterUsername:               spec.MasterUsername,
		PreferredBackupWindow:        spec.BackupWindow,
		PreferredMaintenanceWindow:   spec.MaintenanceWindow,
		DBClusterMembers:             []xmlClusterMember{},
		VpcSecurityGroups:            sgMemberships(spec.SecurityGroupIDs),
		HostedZoneId:                 hostedZoneID,
		StorageEncrypted:             spec.StorageEncrypted,
		KmsKeyId:                     spec.KMSKeyID,
		DbClusterResourceId:          spec.ResourceID,
		DBClusterArn:                 spec.ARN,
		AssociatedRoles:              []struct{}{},
		ClusterCreateTime:            spec.CreatedAt,
		EnabledCloudwatchLogsExports: spec.LogExports,
		DeletionProtection:           spec.DeletionProtection,
		StorageType:                  spec.StorageType,
		TagList:                      tagList(o.Tags),
	}
	if status.Address != "" {
		// One container serves writer and readers.
		x.Endpoint, x.ReaderEndpoint = status.Address, status.Address
	}
	members, _ := s.store.ListChildren(model.KindDBInstance, o.ID)
	for i, m := range members {
		var ms model.DBInstanceSpec
		m.DecodeSpec(&ms)
		x.DBClusterMembers = append(x.DBClusterMembers, xmlClusterMember{
			DBInstanceIdentifier: m.ID, IsClusterWriter: i == 0, DBClusterParameterGroupStatus: "in-sync", PromotionTier: ms.PromotionTier,
		})
	}
	return x
}

type clusterResult struct {
	XMLName   xml.Name     `xml:"Result"`
	DBCluster xmlDBCluster `xml:"DBCluster"`
}

// createCluster creates DocumentDB clusters. Aurora is not implemented.
func (s *service) createCluster(ctx context.Context, p aws.Params) (any, error) {
	engine := p.String("Engine")
	if engine != "docdb" {
		return nil, notImplemented("CreateDBCluster with engine " + engine + " (supported: docdb)")
	}
	if err := rejectUnsupported(p, "CreateDBCluster", "ManageMasterUserPassword", "GlobalClusterIdentifier",
		"SnapshotIdentifier", "RestoreType", "ServerlessV2ScalingConfiguration"); err != nil {
		return nil, err
	}
	id, err := p.Required("DBClusterIdentifier")
	if err != nil {
		return nil, err
	}
	if !identifier.MatchString(id) || len(id) > 63 {
		return nil, invalid("Invalid cluster identifier: %s", id)
	}
	id = strings.ToLower(id)
	spec := model.DBClusterSpec{
		ARN:                s.id.ARN("rds", "cluster:"+id),
		ResourceID:         "cluster-" + aws.NewUniqueID(""),
		Engine:             engine,
		EngineVersion:      p.String("EngineVersion"),
		MasterUsername:     p.String("MasterUsername"),
		MasterPassword:     p.String("MasterUserPassword"),
		Port:               p.Int("Port", 27017),
		SecurityGroupIDs:   nonNil(p.Strings("VpcSecurityGroupIds")),
		StorageEncrypted:   p.Bool("StorageEncrypted", false),
		KMSKeyID:           p.String("KmsKeyId"),
		StorageType:        p.String("StorageType"),
		BackupRetention:    p.Int("BackupRetentionPeriod", 1),
		BackupWindow:       p.String("PreferredBackupWindow"),
		MaintenanceWindow:  p.String("PreferredMaintenanceWindow"),
		DeletionProtection: p.Bool("DeletionProtection", false),
		ParameterGroup:     p.String("DBClusterParameterGroupName"),
		LogExports:         nonNil(p.Strings("EnableCloudwatchLogsExports")),
		CreatedAt:          time.Now().UTC().Format(time.RFC3339),
		RestoreFrom:        p.String(restoreFromKey),
	}
	if spec.EngineVersion == "" {
		spec.EngineVersion = databases.DefaultDocDBVersion
	}
	if spec.MasterUsername == "" || spec.MasterPassword == "" {
		return nil, invalid("MasterUsername and MasterUserPassword are required")
	}
	if _, err := databases.MongoDB(spec.EngineVersion, spec.MasterUsername, spec.MasterPassword, spec.Port, 0); err != nil {
		return nil, invalid("%s", err)
	}
	if spec.ParameterGroup == "" {
		spec.ParameterGroup = "default.docdb" + docdbFamily(spec.EngineVersion)
	}
	if spec.BackupWindow == "" {
		spec.BackupWindow = "03:00-03:30"
	}
	if spec.MaintenanceWindow == "" {
		spec.MaintenanceWindow = "sun:04:00-sun:04:30"
	}
	group := p.String("DBSubnetGroupName")
	if group == "" {
		return nil, notImplemented("CreateDBCluster without DBSubnetGroupName (the default VPC)")
	}
	g, err := s.get(model.KindDBSubnetGroup, group)
	if err != nil {
		return nil, err
	}
	sg := s.subnetGroup(g)
	spec.SubnetGroup, spec.VPCID = g.ID, sg.VpcId
	for _, sub := range sg.Subnets {
		if !slices.Contains(spec.AvailabilityZones, sub.SubnetAvailabilityZone.Name) {
			spec.AvailabilityZones = append(spec.AvailabilityZones, sub.SubnetAvailabilityZone.Name)
		}
	}
	if _, err := s.store.Create(model.KindDBCluster, id, g.ID, spec, p.Tags("Tags")); err != nil {
		if alreadyExists(err) {
			return nil, fault("DBClusterAlreadyExistsFault", http.StatusBadRequest, "DB Cluster already exists")
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindDBCluster, id)
	return clusterResult{DBCluster: s.cluster(o)}, nil
}

type clustersResult struct {
	XMLName    xml.Name       `xml:"Result"`
	DBClusters []xmlDBCluster `xml:"DBClusters>DBCluster"`
}

func (s *service) describeClusters(ctx context.Context, p aws.Params) (any, error) {
	var objs []*store.Object
	if id := p.String("DBClusterIdentifier"); id != "" {
		o, err := s.get(model.KindDBCluster, id)
		if err != nil {
			return nil, err
		}
		objs = []*store.Object{o}
	} else {
		all, err := s.store.List(model.KindDBCluster)
		if err != nil {
			return nil, err
		}
		objs = all
	}
	out := clustersResult{DBClusters: []xmlDBCluster{}}
	fs := filters(p)
	for _, o := range objs {
		var spec model.DBClusterSpec
		o.DecodeSpec(&spec)
		ok, err := aws.Match(fs, map[string][]string{
			"db-cluster-id":          {o.ID, spec.ARN},
			"db-cluster-resource-id": {spec.ResourceID},
			"engine":                 {spec.Engine},
		}, nil)
		if err != nil {
			return nil, invalid("%s", err)
		}
		if ok {
			out.DBClusters = append(out.DBClusters, s.cluster(o))
		}
	}
	return out, nil
}

func (s *service) modifyCluster(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.get(model.KindDBCluster, p.String("DBClusterIdentifier"))
	if err != nil {
		return nil, err
	}
	if err := rejectUnsupported(p, "ModifyDBCluster", "Port",
		"NewDBClusterIdentifier", "ManageMasterUserPassword"); err != nil {
		return nil, err
	}
	var spec model.DBClusterSpec
	o.DecodeSpec(&spec)
	if err := sameEngineVersion(p, "ModifyDBCluster", spec.EngineVersion); err != nil {
		return nil, err
	}
	if p.Has("MasterUserPassword") {
		if err := changePassword(&spec.MasterPassword, &spec.PasswordHistory, p.String("MasterUserPassword")); err != nil {
			return nil, err
		}
	}
	setString(p, "PreferredBackupWindow", &spec.BackupWindow)
	setString(p, "PreferredMaintenanceWindow", &spec.MaintenanceWindow)
	setString(p, "DBClusterParameterGroupName", &spec.ParameterGroup)
	setString(p, "StorageType", &spec.StorageType)
	setInt(p, "BackupRetentionPeriod", &spec.BackupRetention)
	setBool(p, "DeletionProtection", &spec.DeletionProtection)
	if p.Has("VpcSecurityGroupIds") {
		spec.SecurityGroupIDs = nonNil(p.Strings("VpcSecurityGroupIds"))
	}
	if c := p.Map("CloudwatchLogsExportConfiguration"); len(c) > 0 {
		spec.LogExports = applyLogExports(spec.LogExports, c)
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return clusterResult{DBCluster: s.cluster(o)}, nil
}

func (s *service) deleteCluster(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.get(model.KindDBCluster, p.String("DBClusterIdentifier"))
	if err != nil {
		return nil, err
	}
	var spec model.DBClusterSpec
	o.DecodeSpec(&spec)
	if spec.DeletionProtection {
		return nil, fault("InvalidParameterCombination", http.StatusBadRequest,
			"Cannot delete protected Cluster, please disable deletion protection and try again.")
	}
	members, err := s.store.ListChildren(model.KindDBInstance, o.ID)
	if err != nil {
		return nil, err
	}
	if len(members) > 0 {
		return nil, fault("InvalidDBClusterStateFault", http.StatusBadRequest,
			"Cluster cannot be deleted, it still contains DB instances in non-deleting state.")
	}
	if !p.Bool("SkipFinalSnapshot", false) {
		final := p.String("FinalDBSnapshotIdentifier")
		if final == "" {
			return nil, fault("InvalidParameterCombination", http.StatusBadRequest,
				"FinalDBSnapshotIdentifier is required unless SkipFinalSnapshot is specified.")
		}
		if _, err := s.newSnapshot(model.KindDBClusterSnapshot, final, SnapshotOfCluster(s.id, strings.ToLower(final), o.ID, spec, "manual"), o.Tags); err != nil {
			return nil, err
		}
		spec.FinalSnapshot = strings.ToLower(final)
		if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
			return nil, err
		}
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	s.deleteAutomated(model.KindDBClusterSnapshot, o.ID)
	o, _ = s.store.Get(o.Kind, o.ID)
	return clusterResult{DBCluster: s.cluster(o)}, nil
}

type globalClustersResult struct {
	XMLName        xml.Name   `xml:"Result"`
	GlobalClusters []struct{} `xml:"GlobalClusters>GlobalClusterMember"`
}

// describeGlobalClusters reports none: global clusters span regions, and
// Cotton Cloud has one. The DocumentDB provider reads them for every
// cluster.
func (s *service) describeGlobalClusters(ctx context.Context, p aws.Params) (any, error) {
	if id := p.String("GlobalClusterIdentifier"); id != "" {
		return nil, fault("GlobalClusterNotFoundFault", http.StatusNotFound, "Global cluster %s not found.", id)
	}
	return globalClustersResult{GlobalClusters: []struct{}{}}, nil
}
