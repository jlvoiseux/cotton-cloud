package rds

import (
	"context"
	"encoding/xml"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/databases"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

type xmlEndpoint struct {
	Address      string
	Port         int
	HostedZoneId string
}

type xmlParameterGroup struct {
	DBParameterGroupName string
	ParameterApplyStatus string
}

type xmlOptionGroup struct {
	OptionGroupName string
	Status          string
}

type xmlDBInstance struct {
	DBInstanceIdentifier             string
	DBInstanceClass                  string
	Engine                           string
	DBInstanceStatus                 string
	MasterUsername                   string `xml:",omitempty"`
	DBName                           string `xml:",omitempty"`
	Endpoint                         *xmlEndpoint
	AllocatedStorage                 int
	InstanceCreateTime               string
	PreferredBackupWindow            string
	BackupRetentionPeriod            int
	VpcSecurityGroups                []xmlSGMembership   `xml:"VpcSecurityGroups>VpcSecurityGroupMembership"`
	DBParameterGroups                []xmlParameterGroup `xml:"DBParameterGroups>DBParameterGroup"`
	AvailabilityZone                 string
	DBSubnetGroup                    *xmlSubnetGroup
	PreferredMaintenanceWindow       string
	MultiAZ                          bool
	EngineVersion                    string
	AutoMinorVersionUpgrade          bool
	LicenseModel                     string
	Iops                             int              `xml:",omitempty"`
	StorageThroughput                int              `xml:",omitempty"`
	OptionGroupMemberships           []xmlOptionGroup `xml:"OptionGroupMemberships>OptionGroupMembership"`
	PubliclyAccessible               bool
	StorageType                      string
	DbInstancePort                   int
	DBClusterIdentifier              string `xml:",omitempty"`
	StorageEncrypted                 bool
	KmsKeyId                         string `xml:",omitempty"`
	DbiResourceId                    string
	CACertificateIdentifier          string
	CopyTagsToSnapshot               bool
	MonitoringInterval               int
	PromotionTier                    int
	DBInstanceArn                    string
	IAMDatabaseAuthenticationEnabled bool
	PerformanceInsightsEnabled       bool
	EnabledCloudwatchLogsExports     []string `xml:"EnabledCloudwatchLogsExports>member"`
	DeletionProtection               bool
	MaxAllocatedStorage              int       `xml:",omitempty"`
	TagList                          []aws.Tag `xml:"TagList>Tag"`
	CustomerOwnedIpEnabled           bool
	BackupTarget                     string
	NetworkType                      string
	DedicatedLogVolume               bool
	EngineLifecycleSupport           string `xml:",omitempty"`
}

const hostedZoneID = "Z2R2ITUGPM61AM"

func (s *service) instance(o *store.Object) xmlDBInstance {
	var spec model.DBInstanceSpec
	o.DecodeSpec(&spec)
	var status model.DBStatus
	o.DecodeStatus(&status)
	x := xmlDBInstance{
		DBInstanceIdentifier:         o.ID,
		DBInstanceClass:              spec.Class,
		Engine:                       spec.Engine,
		DBInstanceStatus:             aws.DatabaseStatus(o, "failed"),
		MasterUsername:               spec.MasterUsername,
		DBName:                       spec.DBName,
		AllocatedStorage:             spec.AllocatedStorage,
		InstanceCreateTime:           spec.CreatedAt,
		PreferredBackupWindow:        spec.BackupWindow,
		BackupRetentionPeriod:        spec.BackupRetention,
		VpcSecurityGroups:            sgMemberships(aws.SecurityGroupsOr(spec.VPCID, s.instanceGroups(spec))),
		DBParameterGroups:            []xmlParameterGroup{{spec.ParameterGroup, "in-sync"}},
		AvailabilityZone:             spec.AvailabilityZone,
		PreferredMaintenanceWindow:   spec.MaintenanceWindow,
		MultiAZ:                      spec.MultiAZ,
		EngineVersion:                spec.EngineVersion,
		AutoMinorVersionUpgrade:      spec.AutoMinorUpgrade,
		LicenseModel:                 licenseModel(spec.Engine),
		Iops:                         spec.Iops,
		StorageThroughput:            spec.StorageThroughput,
		OptionGroupMemberships:       []xmlOptionGroup{},
		PubliclyAccessible:           spec.PubliclyAccessible,
		StorageType:                  spec.StorageType,
		DbInstancePort:               0,
		DBClusterIdentifier:          spec.Cluster,
		StorageEncrypted:             spec.StorageEncrypted,
		KmsKeyId:                     spec.KMSKeyID,
		DbiResourceId:                spec.ResourceID,
		CACertificateIdentifier:      spec.CACertificate,
		CopyTagsToSnapshot:           spec.CopyTagsToSnapshot,
		MonitoringInterval:           spec.MonitoringInterval,
		PromotionTier:                spec.PromotionTier,
		DBInstanceArn:                spec.ARN,
		PerformanceInsightsEnabled:   spec.PerformanceInsights,
		EnabledCloudwatchLogsExports: spec.LogExports,
		DeletionProtection:           spec.DeletionProtection,
		MaxAllocatedStorage:          spec.MaxAllocatedStorage,
		TagList:                      aws.SortedTags(o.Tags),
		BackupTarget:                 "region",
		NetworkType:                  "IPV4",
	}
	if spec.Engine == "postgres" {
		x.OptionGroupMemberships = []xmlOptionGroup{{"default:postgres-" + major(spec.EngineVersion), "in-sync"}}
		x.EngineLifecycleSupport = "open-source-rds-extended-support"
	}
	if status.Address != "" {
		x.Endpoint = &xmlEndpoint{Address: status.Address, Port: spec.Port, HostedZoneId: hostedZoneID}
	}
	if g, err := s.store.Get(model.KindDBSubnetGroup, spec.SubnetGroup); err == nil {
		sg := s.subnetGroup(g)
		x.DBSubnetGroup = &sg
	}
	return x
}

func licenseModel(engine string) string {
	if engine == "postgres" {
		return "postgresql-license"
	}
	return "na"
}

func major(version string) string {
	m, _, _ := strings.Cut(version, ".")
	return m
}

type instanceResult struct {
	XMLName    xml.Name      `xml:"Result"`
	DBInstance xmlDBInstance `xml:"DBInstance"`
}

// sameEngineVersion accepts an EngineVersion that names the current one
// (the AWS provider sends it after every restore); upgrades are not
// implemented.
func sameEngineVersion(p aws.Params, op, current string) error {
	v := p.String("EngineVersion")
	if v == "" || v == current || strings.HasPrefix(current, v+".") || strings.HasPrefix(v, current+".") {
		return nil
	}
	return aws.NotImplemented("rds", op+" with EngineVersion (an upgrade from "+current+" to "+v+")")
}

// maxPasswordHistory bounds the earlier passwords a spec keeps.
const maxPasswordHistory = 5

// changePassword sets a new master password, keeping the old one until the
// database has applied it.
func changePassword(password *string, history *[]string, next string) error {
	if len(next) < 8 || len(next) > 128 || strings.ContainsAny(next, `/"@ `) {
		return aws.Invalid("MasterUserPassword needs 8 to 128 printable characters other than /, \", @ and space")
	}
	if next == *password {
		return nil
	}
	*history = append(*history, *password)
	if len(*history) > maxPasswordHistory {
		*history = (*history)[len(*history)-maxPasswordHistory:]
	}
	*password = next
	return nil
}

// instanceGroups are an instance's security groups: a DocumentDB one has its
// cluster's.
func (s *service) instanceGroups(spec model.DBInstanceSpec) []string {
	if spec.Cluster == "" {
		return spec.SecurityGroupIDs
	}
	var cs model.DBClusterSpec
	if c, err := s.store.Get(model.KindDBCluster, spec.Cluster); err == nil {
		c.DecodeSpec(&cs)
	}
	return cs.SecurityGroupIDs
}

func (s *service) createInstance(ctx context.Context, p aws.Params) (any, error) {
	return s.newInstance(p, "")
}

// newInstance creates an instance, restored from a snapshot if
// restoreFrom names one.
func (s *service) newInstance(p aws.Params, restoreFrom string) (any, error) {
	if err := p.Unsupported("rds", "CreateDBInstance", "ManageMasterUserPassword", "ReplicationSourceIdentifier",
		"Domain", "EnableCustomerOwnedIp", "CustomIamInstanceProfile", "DBSnapshotIdentifier", "MultiTenant"); err != nil {
		return nil, err
	}
	id, err := p.Required("DBInstanceIdentifier")
	if err != nil {
		return nil, err
	}
	if !identifier.MatchString(id) || len(id) > 63 {
		return nil, aws.Invalid("bad database identifier: %s", id)
	}
	id = strings.ToLower(id)
	engine, err := p.Required("Engine")
	if err != nil {
		return nil, err
	}
	class, err := p.Required("DBInstanceClass")
	if err != nil {
		return nil, err
	}
	if _, err := model.DBClass(class); err != nil {
		return nil, aws.Invalid("%s", err)
	}
	spec := model.DBInstanceSpec{
		ARN:                 s.id.ARN("rds", "db:"+id),
		ResourceID:          "db-" + aws.NewUniqueID(""),
		Engine:              engine,
		EngineVersion:       p.String("EngineVersion"),
		Class:               class,
		DBName:              p.String("DBName"),
		MasterUsername:      p.String("MasterUsername"),
		MasterPassword:      p.String("MasterUserPassword"),
		SecurityGroupIDs:    nonNil(p.Strings("VpcSecurityGroupIds")),
		AllocatedStorage:    p.Int("AllocatedStorage", 0),
		MaxAllocatedStorage: p.Int("MaxAllocatedStorage", 0),
		StorageType:         p.String("StorageType"),
		Iops:                p.Int("Iops", 0),
		StorageThroughput:   p.Int("StorageThroughput", 0),
		MultiAZ:             p.Bool("MultiAZ", false),
		AvailabilityZone:    p.String("AvailabilityZone"),
		PubliclyAccessible:  p.Bool("PubliclyAccessible", false),
		StorageEncrypted:    p.Bool("StorageEncrypted", false),
		KMSKeyID:            p.String("KmsKeyId"),
		BackupRetention:     p.Int("BackupRetentionPeriod", 1),
		BackupWindow:        p.String("PreferredBackupWindow"),
		MaintenanceWindow:   p.String("PreferredMaintenanceWindow"),
		DeletionProtection:  p.Bool("DeletionProtection", false),
		AutoMinorUpgrade:    p.Bool("AutoMinorVersionUpgrade", true),
		CopyTagsToSnapshot:  p.Bool("CopyTagsToSnapshot", false),
		ParameterGroup:      p.String("DBParameterGroupName"),
		LogExports:          nonNil(p.Strings("EnableCloudwatchLogsExports")),
		PromotionTier:       p.Int("PromotionTier", 1),
		PerformanceInsights: p.Bool("EnablePerformanceInsights", false),
		MonitoringInterval:  p.Int("MonitoringInterval", 0),
		CACertificate:       p.String("CACertificateIdentifier"),
		CreatedAt:           time.Now().UTC().Format(time.RFC3339),
		RestoreFrom:         restoreFrom,
		Seed:                p.Tags("Tags")[model.TagSeed],
	}
	if err := model.CheckMemoryTag(p.Tags("Tags")); err != nil {
		return nil, aws.Invalid("%s", err)
	}
	if spec.BackupWindow == "" {
		spec.BackupWindow = "03:00-03:30"
	}
	if spec.MaintenanceWindow == "" {
		spec.MaintenanceWindow = "sun:04:00-sun:04:30"
	}
	if spec.CACertificate == "" {
		spec.CACertificate = "rds-ca-rsa2048-g1"
	}
	parent := ""
	switch engine {
	case "postgres":
		if err := s.postgresInstance(p, &spec); err != nil {
			return nil, err
		}
		parent = spec.SubnetGroup
	case "docdb":
		if err := s.docdbInstance(p, &spec); err != nil {
			return nil, err
		}
		parent = spec.Cluster
	default:
		return nil, aws.NotImplemented("rds", "CreateDBInstance with engine "+engine+" (supported: postgres, docdb)")
	}
	o, err := s.store.Create(model.KindDBInstance, id, parent, spec, p.Tags("Tags"))
	if err != nil {
		if apierr.IsAlreadyExists(err) {
			return nil, aws.Fault("DBInstanceAlreadyExists", http.StatusBadRequest, "a DB instance with this identifier exists already")
		}
		return nil, err
	}
	return instanceResult{DBInstance: s.instance(o)}, nil
}

func (s *service) postgresInstance(p aws.Params, spec *model.DBInstanceSpec) error {
	if spec.EngineVersion == "" {
		spec.EngineVersion = databases.DefaultPostgresVersion
	}
	if spec.MasterUsername == "" || spec.MasterPassword == "" {
		return aws.Invalid("MasterUsername and MasterUserPassword are required")
	}
	if spec.AllocatedStorage == 0 {
		return aws.Invalid("AllocatedStorage is missing")
	}
	if p.Has("DBClusterIdentifier") {
		return aws.NotImplemented("rds", "Aurora")
	}
	spec.Port = p.Int("Port", 5432)
	if _, err := databases.Postgres(spec.EngineVersion, spec.MasterUsername, spec.MasterPassword, spec.DBName, spec.Port, 0); err != nil {
		return aws.Invalid("%s", err)
	}
	if spec.StorageType == "" {
		spec.StorageType = "gp2"
	}
	if spec.ParameterGroup == "" {
		spec.ParameterGroup = "default.postgres" + major(spec.EngineVersion)
	}
	group := p.String("DBSubnetGroupName")
	if group == "" {
		return aws.NotImplemented("rds", "CreateDBInstance without DBSubnetGroupName (the default VPC)")
	}
	g, err := s.get(model.KindDBSubnetGroup, group)
	if err != nil {
		return err
	}
	var gs model.SubnetGroupSpec
	g.DecodeSpec(&gs)
	spec.SubnetGroup, spec.VPCID = g.ID, gs.VPCID
	if err := aws.CheckSecurityGroups(s.store, spec.VPCID, spec.SecurityGroupIDs); err != nil {
		return err
	}
	if spec.AvailabilityZone == "" {
		spec.AvailabilityZone = s.id.Region + "a"
	}
	return nil
}

// docdbInstance makes a DocumentDB instance a member of its cluster.
func (s *service) docdbInstance(p aws.Params, spec *model.DBInstanceSpec) error {
	clusterID, err := p.Required("DBClusterIdentifier")
	if err != nil {
		return err
	}
	c, err := s.get(model.KindDBCluster, clusterID)
	if err != nil {
		return err
	}
	if c.Deleting {
		return aws.Fault("InvalidDBClusterStateFault", http.StatusBadRequest, "DB cluster %s is being deleted.", c.ID)
	}
	var cs model.DBClusterSpec
	c.DecodeSpec(&cs)
	spec.Cluster, spec.SubnetGroup, spec.VPCID = c.ID, cs.SubnetGroup, cs.VPCID
	spec.EngineVersion, spec.Port = cs.EngineVersion, cs.Port
	spec.MasterUsername = cs.MasterUsername
	spec.StorageEncrypted, spec.KMSKeyID = cs.StorageEncrypted, cs.KMSKeyID
	spec.BackupRetention, spec.BackupWindow = cs.BackupRetention, cs.BackupWindow
	spec.StorageType = "aurora"
	spec.AllocatedStorage = 1
	spec.ParameterGroup = "default.docdb" + docdbFamily(cs.EngineVersion)
	if spec.AvailabilityZone == "" {
		spec.AvailabilityZone = s.id.Region + "a"
	}
	return nil
}

func docdbFamily(version string) string {
	m, rest, _ := strings.Cut(version, ".")
	minor, _, _ := strings.Cut(rest, ".")
	return m + "." + minor
}

type instancesResult struct {
	XMLName     xml.Name        `xml:"Result"`
	DBInstances []xmlDBInstance `xml:"DBInstances>DBInstance"`
}

func (s *service) describeInstances(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.list(model.KindDBInstance, p.String("DBInstanceIdentifier"))
	if err != nil {
		return nil, err
	}
	out := instancesResult{DBInstances: []xmlDBInstance{}}
	fs := filters(p)
	for _, o := range objs {
		var spec model.DBInstanceSpec
		o.DecodeSpec(&spec)
		ok, err := aws.Match(fs, map[string][]string{
			"db-instance-id":  {o.ID, spec.ARN},
			"dbi-resource-id": {spec.ResourceID},
			"db-cluster-id":   {spec.Cluster},
			"engine":          {spec.Engine},
		}, nil)
		if err != nil {
			return nil, aws.Invalid("%s", err)
		}
		if ok {
			out.DBInstances = append(out.DBInstances, s.instance(o))
		}
	}
	return out, nil
}

func (s *service) modifyInstance(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.get(model.KindDBInstance, p.String("DBInstanceIdentifier"))
	if err != nil {
		return nil, err
	}
	if err := p.Unsupported("rds", "ModifyDBInstance", "DBPortNumber",
		"NewDBInstanceIdentifier", "DBSubnetGroupName", "ManageMasterUserPassword", "DBClusterIdentifier"); err != nil {
		return nil, err
	}
	var spec model.DBInstanceSpec
	o.DecodeSpec(&spec)
	if err := sameEngineVersion(p, "ModifyDBInstance", spec.EngineVersion); err != nil {
		return nil, err
	}
	if p.Has("MasterUserPassword") {
		if spec.Cluster != "" {
			return nil, aws.Invalid("a DocumentDB instance's master password is its cluster's: use ModifyDBCluster")
		}
		if err := changePassword(&spec.MasterPassword, &spec.PasswordHistory, p.String("MasterUserPassword")); err != nil {
			return nil, err
		}
	}
	p.SetString("DBInstanceClass", &spec.Class)
	if _, err := model.DBClass(spec.Class); err != nil {
		return nil, aws.Invalid("%s", err)
	}
	// Everything else is a record.
	p.SetString("StorageType", &spec.StorageType)
	p.SetString("PreferredBackupWindow", &spec.BackupWindow)
	p.SetString("PreferredMaintenanceWindow", &spec.MaintenanceWindow)
	p.SetString("DBParameterGroupName", &spec.ParameterGroup)
	p.SetString("CACertificateIdentifier", &spec.CACertificate)
	p.SetInt("AllocatedStorage", &spec.AllocatedStorage)
	p.SetInt("MaxAllocatedStorage", &spec.MaxAllocatedStorage)
	p.SetInt("Iops", &spec.Iops)
	p.SetInt("StorageThroughput", &spec.StorageThroughput)
	p.SetInt("BackupRetentionPeriod", &spec.BackupRetention)
	p.SetInt("MonitoringInterval", &spec.MonitoringInterval)
	p.SetInt("PromotionTier", &spec.PromotionTier)
	p.SetBool("MultiAZ", &spec.MultiAZ)
	p.SetBool("PubliclyAccessible", &spec.PubliclyAccessible)
	p.SetBool("DeletionProtection", &spec.DeletionProtection)
	p.SetBool("AutoMinorVersionUpgrade", &spec.AutoMinorUpgrade)
	p.SetBool("CopyTagsToSnapshot", &spec.CopyTagsToSnapshot)
	p.SetBool("EnablePerformanceInsights", &spec.PerformanceInsights)
	if p.Has("VpcSecurityGroupIds") {
		if spec.Cluster != "" {
			return nil, aws.Invalid("a DocumentDB instance's security groups are its cluster's: use ModifyDBCluster")
		}
		spec.SecurityGroupIDs = nonNil(p.Strings("VpcSecurityGroupIds"))
		if err := aws.CheckSecurityGroups(s.store, spec.VPCID, spec.SecurityGroupIDs); err != nil {
			return nil, err
		}
	}
	if c := p.Map("CloudwatchLogsExportConfiguration"); len(c) > 0 {
		spec.LogExports = applyLogExports(spec.LogExports, c)
	}
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, err
	}
	o = s.store.Refresh(o)
	return instanceResult{DBInstance: s.instance(o)}, nil
}

func (s *service) deleteInstance(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.get(model.KindDBInstance, p.String("DBInstanceIdentifier"))
	if err != nil {
		return nil, err
	}
	if o.Deleting {
		return nil, aws.Fault("InvalidDBInstanceState", http.StatusBadRequest, "DB instance %s is already being deleted.", o.ID)
	}
	var spec model.DBInstanceSpec
	o.DecodeSpec(&spec)
	if spec.DeletionProtection {
		return nil, aws.Fault("InvalidParameterCombination", http.StatusBadRequest,
			"instance has deletion protection on: disable deletion protection to delete it")
	}
	if spec.Cluster == "" { // DocumentDB instances are snapshotted with their cluster
		final, err := s.takeFinal(p, o, func(id string) model.DBSnapshotSpec {
			return SnapshotOfInstance(s.id, id, o.ID, spec, "manual")
		})
		if err != nil {
			return nil, err
		}
		if final != "" {
			spec.FinalSnapshot = final
			if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
				return nil, err
			}
		}
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	if p.Bool("DeleteAutomatedBackups", true) {
		if err := s.deleteAutomated(model.KindDBSnapshot, o.ID); err != nil {
			return nil, err
		}
	}
	o = s.store.Refresh(o)
	return instanceResult{DBInstance: s.instance(o)}, nil
}

// deleteAutomated deletes a database's automated snapshots, as AWS does
// with the database.
func (s *service) deleteAutomated(kind, source string) error {
	snaps, err := s.store.ListChildren(kind, source)
	if err != nil {
		return err
	}
	for _, o := range snaps {
		var spec model.DBSnapshotSpec
		o.DecodeSpec(&spec)
		if spec.Type == "automated" {
			if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// takeFinal records the final snapshot of a database being deleted,
// unless SkipFinalSnapshot, and returns its id: the database's spec names
// it, and its finalizer waits for it before the container goes.
func (s *service) takeFinal(p aws.Params, o *store.Object, snapshot func(id string) model.DBSnapshotSpec) (string, error) {
	if p.Bool("SkipFinalSnapshot", false) {
		return "", nil
	}
	id := p.String("FinalDBSnapshotIdentifier")
	if id == "" {
		return "", aws.Fault("InvalidParameterCombination", http.StatusBadRequest,
			"FinalDBSnapshotIdentifier is required unless SkipFinalSnapshot is specified.")
	}
	kind := model.KindDBSnapshot
	if o.Kind == model.KindDBCluster {
		kind = model.KindDBClusterSnapshot
	}
	id = strings.ToLower(id)
	if _, err := s.newSnapshot(kind, id, snapshot(id), o.Tags); err != nil {
		return "", err
	}
	return id, nil
}

// --- helpers ---

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func applyLogExports(current []string, c aws.Params) []string {
	set := map[string]bool{}
	for _, t := range current {
		set[t] = true
	}
	for _, t := range c.Strings("EnableLogTypes") {
		set[t] = true
	}
	for _, t := range c.Strings("DisableLogTypes") {
		delete(set, t)
	}
	out := []string{}
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}
