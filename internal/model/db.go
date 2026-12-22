package model

import (
	"fmt"
	"strings"
)

const (
	KindDBSubnetGroup         = "rds-subnet-group"
	KindDBInstance            = "rds-instance"
	KindDBCluster             = "rds-cluster" // DocumentDB clusters
	KindCacheSubnetGroup      = "cache-subnet-group"
	KindCacheReplicationGroup = "cache-replication-group"
	// Snapshots are dumps of a database, kept as files on the Mac.
	KindDBSnapshot        = "rds-snapshot"         // of an RDS instance
	KindDBClusterSnapshot = "rds-cluster-snapshot" // of a DocumentDB cluster
)

// DBSnapshotSpec is a snapshot of an RDS instance or a DocumentDB cluster:
// what a restore needs to recreate the database, and the dump.
type DBSnapshotSpec struct {
	ARN              string `json:"arn"`
	Source           string `json:"source"` // instance or cluster id
	Engine           string `json:"engine"`
	EngineVersion    string `json:"engineVersion"`
	Type             string `json:"type"` // manual or automated
	MasterUsername   string `json:"masterUsername"`
	MasterPassword   string `json:"masterPassword"`
	DBName           string `json:"dbName,omitempty"`
	Port             int    `json:"port"`
	VPCID            string `json:"vpcId"`
	SubnetGroup      string `json:"subnetGroup"`
	Class            string `json:"class,omitempty"`
	AllocatedStorage int    `json:"allocatedStorage"`
	StorageType      string `json:"storageType"`
	AvailabilityZone string `json:"availabilityZone,omitempty"`
	// A restore is encrypted as the source was.
	StorageEncrypted bool   `json:"storageEncrypted,omitempty"`
	KMSKeyID         string `json:"kmsKeyId,omitempty"`
	SourceCreatedAt  string `json:"sourceCreatedAt"`
	CreatedAt        string `json:"createdAt"`
	// Imported snapshots come from cotton restore: their file is already
	// there.
	Imported bool `json:"imported,omitempty"`
}

// DBSnapshotStatus is where the dump is.
type DBSnapshotStatus struct {
	File      string `json:"file"`
	SizeBytes int64  `json:"sizeBytes"`
	// Failures counts the dumps that failed; the snapshot fails for good
	// after a few.
	Failures int `json:"failures,omitempty"`
}

// TagSeed seeds a new database once it is up, from a dump in the seed
// directory (a SQL file for Postgres, a mongodump --archive --gzip for
// DocumentDB) or from a snapshot ("snapshot:<id>"). It is read when the
// database is created: changing it later never touches the data.
const TagSeed = "cotton.cloud/seed"

// SubnetGroupSpec is an RDS/DocumentDB or ElastiCache subnet group: a
// record naming the VPC its databases join.
type SubnetGroupSpec struct {
	ARN         string   `json:"arn"`
	Description string   `json:"description"`
	VPCID       string   `json:"vpcId"`
	SubnetIDs   []string `json:"subnetIds"`
}

// DBInstanceSpec is an RDS instance (Postgres, realized as a container on
// its VPC's network) or a DocumentDB instance (a record served by its
// cluster's container).
type DBInstanceSpec struct {
	ARN            string `json:"arn"`
	ResourceID     string `json:"resourceId"` // db-..., the provider's id
	Engine         string `json:"engine"`
	EngineVersion  string `json:"engineVersion"`
	Class          string `json:"class"`
	Cluster        string `json:"cluster,omitempty"` // DocumentDB
	DBName         string `json:"dbName,omitempty"`
	MasterUsername string `json:"masterUsername,omitempty"`
	MasterPassword string `json:"masterPassword,omitempty"`
	// PasswordHistory are the earlier master passwords, newest last: the
	// database may still hold one until the change is applied.
	PasswordHistory     []string `json:"passwordHistory,omitempty"`
	Port                int      `json:"port"`
	SubnetGroup         string   `json:"subnetGroup"`
	VPCID               string   `json:"vpcId"`
	SecurityGroupIDs    []string `json:"securityGroupIds"`
	AllocatedStorage    int      `json:"allocatedStorage"`
	MaxAllocatedStorage int      `json:"maxAllocatedStorage,omitempty"`
	StorageType         string   `json:"storageType"`
	Iops                int      `json:"iops,omitempty"`
	StorageThroughput   int      `json:"storageThroughput,omitempty"`
	MultiAZ             bool     `json:"multiAz"`
	AvailabilityZone    string   `json:"availabilityZone"`
	PubliclyAccessible  bool     `json:"publiclyAccessible"`
	StorageEncrypted    bool     `json:"storageEncrypted"`
	KMSKeyID            string   `json:"kmsKeyId,omitempty"`
	BackupRetention     int      `json:"backupRetention"`
	BackupWindow        string   `json:"backupWindow"`
	MaintenanceWindow   string   `json:"maintenanceWindow"`
	DeletionProtection  bool     `json:"deletionProtection"`
	AutoMinorUpgrade    bool     `json:"autoMinorUpgrade"`
	CopyTagsToSnapshot  bool     `json:"copyTagsToSnapshot"`
	ParameterGroup      string   `json:"parameterGroup"`
	LogExports          []string `json:"logExports"`
	PromotionTier       int      `json:"promotionTier"`
	PerformanceInsights bool     `json:"performanceInsights"`
	MonitoringInterval  int      `json:"monitoringInterval"`
	CACertificate       string   `json:"caCertificate"`
	CreatedAt           string   `json:"createdAt"`
	// RestoreFrom is the snapshot the instance was restored from; Seed is
	// TagSeed when it was created.
	RestoreFrom string `json:"restoreFrom,omitempty"`
	Seed        string `json:"seed,omitempty"`
	// FinalSnapshot is taken before the instance is deleted.
	FinalSnapshot string `json:"finalSnapshot,omitempty"`
}

// DBClusterSpec is a DocumentDB cluster, realized as a MongoDB container.
type DBClusterSpec struct {
	ARN                string   `json:"arn"`
	ResourceID         string   `json:"resourceId"` // cluster-...
	Engine             string   `json:"engine"`
	EngineVersion      string   `json:"engineVersion"`
	MasterUsername     string   `json:"masterUsername"`
	MasterPassword     string   `json:"masterPassword"`
	PasswordHistory    []string `json:"passwordHistory,omitempty"` // as DBInstanceSpec's
	Port               int      `json:"port"`
	SubnetGroup        string   `json:"subnetGroup"`
	VPCID              string   `json:"vpcId"`
	SecurityGroupIDs   []string `json:"securityGroupIds"`
	AvailabilityZones  []string `json:"availabilityZones"`
	StorageEncrypted   bool     `json:"storageEncrypted"`
	KMSKeyID           string   `json:"kmsKeyId,omitempty"`
	StorageType        string   `json:"storageType,omitempty"`
	BackupRetention    int      `json:"backupRetention"`
	BackupWindow       string   `json:"backupWindow"`
	MaintenanceWindow  string   `json:"maintenanceWindow"`
	DeletionProtection bool     `json:"deletionProtection"`
	ParameterGroup     string   `json:"parameterGroup"`
	LogExports         []string `json:"logExports"`
	CreatedAt          string   `json:"createdAt"`
	RestoreFrom        string   `json:"restoreFrom,omitempty"` // as DBInstanceSpec's
	Seed               string   `json:"seed,omitempty"`
	FinalSnapshot      string   `json:"finalSnapshot,omitempty"`
}

// CacheReplicationGroupSpec is an ElastiCache replication group (Redis OSS
// or Valkey), realized as one Valkey container. Replicas are records: every
// member is served by that container.
type CacheReplicationGroupSpec struct {
	ARN                     string   `json:"arn"`
	Description             string   `json:"description"`
	Engine                  string   `json:"engine"` // redis or valkey
	EngineVersion           string   `json:"engineVersion"`
	NodeType                string   `json:"nodeType"`
	NumCacheClusters        int      `json:"numCacheClusters"`
	Port                    int      `json:"port"`
	SubnetGroup             string   `json:"subnetGroup"`
	VPCID                   string   `json:"vpcId"`
	SecurityGroupIDs        []string `json:"securityGroupIds"`
	AutomaticFailover       bool     `json:"automaticFailover"`
	MultiAZ                 bool     `json:"multiAz"`
	AtRestEncryption        bool     `json:"atRestEncryption"`
	TransitEncryption       bool     `json:"transitEncryption"`
	AuthToken               string   `json:"authToken,omitempty"`
	SnapshotRetention       int      `json:"snapshotRetention"`
	SnapshotWindow          string   `json:"snapshotWindow"`
	MaintenanceWindow       string   `json:"maintenanceWindow"`
	ParameterGroup          string   `json:"parameterGroup"`
	AutoMinorVersionUpgrade bool     `json:"autoMinorVersionUpgrade"`
	PreferredAZs            []string `json:"preferredAzs,omitempty"`
	CreatedAt               string   `json:"createdAt"`
}

// DBStatus is the actual state of a database container.
type DBStatus struct {
	Container string `json:"container"`
	// Address is the stable hostname on the VPC network, as AWS's endpoint
	// address; the port is the engine's.
	Address string `json:"address"`
	Port    int    `json:"port"`
	// HostPort is the port published on the Mac's 127.0.0.1.
	HostPort int `json:"hostPort"`
	// Exporter is the Prometheus exporter's address on the VPC network, if
	// one runs.
	Exporter string `json:"exporter,omitempty"`
	// MemoryBytes is the container's memory cap.
	MemoryBytes int64 `json:"memoryBytes,omitempty"`
	// Restored is the dump loaded into the database (a snapshot id or a
	// seed file), so it is loaded once.
	Restored string `json:"restored,omitempty"`
	// RestoreStarted is the dump being loaded: found with Restored unset,
	// the load was interrupted and the data is started over.
	RestoreStarted string `json:"restoreStarted,omitempty"`
	// PasswordHash is the SHA-256 of the master password the database was
	// last set to.
	PasswordHash string `json:"passwordHash,omitempty"`
}

// TagMaxMemoryPolicy sets an ElastiCache group's eviction policy
// (maxmemory-policy), volatile-lru by default.
const TagMaxMemoryPolicy = "cotton.cloud/maxmemory-policy"

// DBAddress is a database's hostname on its VPC network, by service
// (rds, docdb, cache).
func DBAddress(id, service string) string {
	return strings.ToLower(id) + "." + service + ".cotton.internal"
}

// DBContainerName is a database's container.
func DBContainerName(instance, service, id string) string {
	return fmt.Sprintf("%s-%s-%s", instance, service, strings.ToLower(id))
}
