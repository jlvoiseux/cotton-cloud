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
)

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
	ARN                 string   `json:"arn"`
	ResourceID          string   `json:"resourceId"` // db-..., the provider's id
	Engine              string   `json:"engine"`
	EngineVersion       string   `json:"engineVersion"`
	Class               string   `json:"class"`
	Cluster             string   `json:"cluster,omitempty"` // DocumentDB
	DBName              string   `json:"dbName,omitempty"`
	MasterUsername      string   `json:"masterUsername,omitempty"`
	MasterPassword      string   `json:"masterPassword,omitempty"`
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
}

// DBClusterSpec is a DocumentDB cluster, realized as a MongoDB container.
type DBClusterSpec struct {
	ARN                string   `json:"arn"`
	ResourceID         string   `json:"resourceId"` // cluster-...
	Engine             string   `json:"engine"`
	EngineVersion      string   `json:"engineVersion"`
	MasterUsername     string   `json:"masterUsername"`
	MasterPassword     string   `json:"masterPassword"`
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
