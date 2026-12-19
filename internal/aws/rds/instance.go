package rds

import (
	"context"
	"encoding/xml"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/databases"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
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
	MaxAllocatedStorage              int      `xml:",omitempty"`
	TagList                          []xmlTag `xml:"TagList>Tag"`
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
		DBInstanceStatus:             dbStatus(o),
		MasterUsername:               spec.MasterUsername,
		DBName:                       spec.DBName,
		AllocatedStorage:             spec.AllocatedStorage,
		InstanceCreateTime:           spec.CreatedAt,
		PreferredBackupWindow:        spec.BackupWindow,
		BackupRetentionPeriod:        spec.BackupRetention,
		VpcSecurityGroups:            sgMemberships(spec.SecurityGroupIDs),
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
		TagList:                      tagList(o.Tags),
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

// rejectUnsupported refuses parameters for features Cotton Cloud does not
// have, rather than ignoring them.
func rejectUnsupported(p aws.Params, op string, names ...string) error {
	for _, n := range names {
		if p.Has(n) && p.String(n) != "false" {
			return notImplemented(op + " with " + n)
		}
	}
	return nil
}

// sameEngineVersion accepts an EngineVersion that names the current one
// (the AWS provider sends it after every restore); upgrades are not
// implemented.
func sameEngineVersion(p aws.Params, op, current string) error {
	v := p.String("EngineVersion")
	if v == "" || v == current || strings.HasPrefix(current, v+".") || strings.HasPrefix(v, current+".") {
		return nil
	}
	return notImplemented(op + " with EngineVersion (an upgrade from " + current + " to " + v + ")")
}

// maxPasswordHistory bounds the earlier passwords a spec keeps.
const maxPasswordHistory = 5

// changePassword sets a new master password, keeping the old one until the
// database has applied it.
func changePassword(password *string, history *[]string, next string) error {
	if len(next) < 8 || len(next) > 128 || strings.ContainsAny(next, `/"@ `) {
		return invalid("The parameter MasterUserPassword is not a valid password: it must hold 8 to 128 printable characters other than /, \", @ and space.")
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

func (s *service) createInstance(ctx context.Context, p aws.Params) (any, error) {
	if err := rejectUnsupported(p, "CreateDBInstance", "ManageMasterUserPassword", "ReplicationSourceIdentifier",
		"Domain", "EnableCustomerOwnedIp", "CustomIamInstanceProfile", "DBSnapshotIdentifier", "MultiTenant"); err != nil {
		return nil, err
	}
	id, err := p.Required("DBInstanceIdentifier")
	if err != nil {
		return nil, err
	}
	if !identifier.MatchString(id) || len(id) > 63 {
		return nil, invalid("Invalid database identifier: %s", id)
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
		return nil, invalid("%s", err)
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
		RestoreFrom:         p.String(restoreFromKey),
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
		return nil, notImplemented("CreateDBInstance with engine " + engine + " (supported: postgres, docdb)")
	}
	if _, err := s.store.Create(model.KindDBInstance, id, parent, spec, p.Tags("Tags")); err != nil {
		if alreadyExists(err) {
			return nil, fault("DBInstanceAlreadyExists", http.StatusBadRequest, "DB instance already exists")
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindDBInstance, id)
	return instanceResult{DBInstance: s.instance(o)}, nil
}

func (s *service) postgresInstance(p aws.Params, spec *model.DBInstanceSpec) error {
	if spec.EngineVersion == "" {
		spec.EngineVersion = databases.DefaultPostgresVersion
	}
	if spec.MasterUsername == "" || spec.MasterPassword == "" {
		return invalid("MasterUsername and MasterUserPassword are required")
	}
	if spec.AllocatedStorage == 0 {
		return invalid("The parameter AllocatedStorage must be provided and must not be null.")
	}
	if p.Has("DBClusterIdentifier") {
		return notImplemented("Aurora")
	}
	spec.Port = p.Int("Port", 5432)
	if _, err := databases.Postgres(spec.EngineVersion, spec.MasterUsername, spec.MasterPassword, spec.DBName, spec.Port, 0); err != nil {
		return invalid("%s", err)
	}
	if spec.StorageType == "" {
		spec.StorageType = "gp2"
	}
	if spec.ParameterGroup == "" {
		spec.ParameterGroup = "default.postgres" + major(spec.EngineVersion)
	}
	group := p.String("DBSubnetGroupName")
	if group == "" {
		return notImplemented("CreateDBInstance without DBSubnetGroupName (the default VPC)")
	}
	g, err := s.get(model.KindDBSubnetGroup, group)
	if err != nil {
		return err
	}
	var gs model.SubnetGroupSpec
	g.DecodeSpec(&gs)
	spec.SubnetGroup, spec.VPCID = g.ID, gs.VPCID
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
		return fault("InvalidDBClusterStateFault", http.StatusBadRequest, "DB cluster %s is being deleted.", c.ID)
	}
	var cs model.DBClusterSpec
	c.DecodeSpec(&cs)
	spec.Cluster, spec.SubnetGroup, spec.VPCID = c.ID, cs.SubnetGroup, cs.VPCID
	spec.EngineVersion, spec.Port = cs.EngineVersion, cs.Port
	spec.MasterUsername = cs.MasterUsername
	spec.SecurityGroupIDs = cs.SecurityGroupIDs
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
	var objs []*store.Object
	if id := p.String("DBInstanceIdentifier"); id != "" {
		o, err := s.get(model.KindDBInstance, id)
		if err != nil {
			return nil, err
		}
		objs = []*store.Object{o}
	} else {
		all, err := s.store.List(model.KindDBInstance)
		if err != nil {
			return nil, err
		}
		objs = all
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
			return nil, invalid("%s", err)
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
	if err := rejectUnsupported(p, "ModifyDBInstance", "DBPortNumber",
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
			return nil, invalid("The master password of a DocumentDB instance is its cluster's: use ModifyDBCluster")
		}
		if err := changePassword(&spec.MasterPassword, &spec.PasswordHistory, p.String("MasterUserPassword")); err != nil {
			return nil, err
		}
	}
	// Everything else is a record.
	setString(p, "DBInstanceClass", &spec.Class)
	setString(p, "StorageType", &spec.StorageType)
	setString(p, "PreferredBackupWindow", &spec.BackupWindow)
	setString(p, "PreferredMaintenanceWindow", &spec.MaintenanceWindow)
	setString(p, "DBParameterGroupName", &spec.ParameterGroup)
	setString(p, "CACertificateIdentifier", &spec.CACertificate)
	setInt(p, "AllocatedStorage", &spec.AllocatedStorage)
	setInt(p, "MaxAllocatedStorage", &spec.MaxAllocatedStorage)
	setInt(p, "Iops", &spec.Iops)
	setInt(p, "StorageThroughput", &spec.StorageThroughput)
	setInt(p, "BackupRetentionPeriod", &spec.BackupRetention)
	setInt(p, "MonitoringInterval", &spec.MonitoringInterval)
	setInt(p, "PromotionTier", &spec.PromotionTier)
	setBool(p, "MultiAZ", &spec.MultiAZ)
	setBool(p, "PubliclyAccessible", &spec.PubliclyAccessible)
	setBool(p, "DeletionProtection", &spec.DeletionProtection)
	setBool(p, "AutoMinorVersionUpgrade", &spec.AutoMinorUpgrade)
	setBool(p, "CopyTagsToSnapshot", &spec.CopyTagsToSnapshot)
	setBool(p, "EnablePerformanceInsights", &spec.PerformanceInsights)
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
	return instanceResult{DBInstance: s.instance(o)}, nil
}

func (s *service) deleteInstance(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.get(model.KindDBInstance, p.String("DBInstanceIdentifier"))
	if err != nil {
		return nil, err
	}
	var spec model.DBInstanceSpec
	o.DecodeSpec(&spec)
	if spec.DeletionProtection {
		return nil, fault("InvalidParameterCombination", http.StatusBadRequest,
			"Cannot delete protected DB Instance, please disable deletion protection and try again.")
	}
	if spec.Cluster == "" && !p.Bool("SkipFinalSnapshot", false) {
		// The final snapshot is taken before the container goes: the
		// database's finalizer waits for it.
		final := p.String("FinalDBSnapshotIdentifier")
		if final == "" {
			return nil, fault("InvalidParameterCombination", http.StatusBadRequest,
				"FinalDBSnapshotIdentifier is required unless SkipFinalSnapshot is specified.")
		}
		if _, err := s.newSnapshot(model.KindDBSnapshot, final, SnapshotOfInstance(s.id, strings.ToLower(final), o.ID, spec, "manual"), o.Tags); err != nil {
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
	if p.Bool("DeleteAutomatedBackups", true) {
		s.deleteAutomated(model.KindDBSnapshot, o.ID)
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return instanceResult{DBInstance: s.instance(o)}, nil
}

// deleteAutomated deletes a database's automated snapshots, as AWS does
// with the database.
func (s *service) deleteAutomated(kind, source string) {
	snaps, _ := s.store.ListChildren(kind, source)
	for _, o := range snaps {
		var spec model.DBSnapshotSpec
		o.DecodeSpec(&spec)
		if spec.Type == "automated" {
			s.store.MarkDeleting(o.Kind, o.ID)
		}
	}
}

// --- helpers ---

func setString(p aws.Params, key string, v *string) {
	if p.Has(key) {
		*v = p.String(key)
	}
}

func setInt(p aws.Params, key string, v *int) {
	if p.Has(key) {
		*v = p.Int(key, *v)
	}
}

func setBool(p aws.Params, key string, v *bool) {
	if p.Has(key) {
		*v = p.Bool(key, *v)
	}
}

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
