package rds

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Snapshots are dumps (pg_dumpall, mongodump) kept as files on the Mac,
// taken by internal/databases. A restore creates a database that loads the
// dump once it is up. Final snapshots are taken before a database's
// container goes; automated ones follow the backup retention period.

type xmlDBSnapshot struct {
	DBSnapshotIdentifier             string
	DBInstanceIdentifier             string
	SnapshotCreateTime               string `xml:",omitempty"`
	Engine                           string
	AllocatedStorage                 int
	Status                           string
	Port                             int
	AvailabilityZone                 string
	VpcId                            string
	InstanceCreateTime               string
	MasterUsername                   string
	EngineVersion                    string
	LicenseModel                     string
	SnapshotType                     string
	PercentProgress                  int
	StorageType                      string
	Encrypted                        bool
	DBSnapshotArn                    string
	IAMDatabaseAuthenticationEnabled bool
	DbiResourceId                    string
	TagList                          []xmlTag `xml:"TagList>Tag"`
	OriginalSnapshotCreateTime       string   `xml:",omitempty"`
	SnapshotTarget                   string
}

type xmlDBClusterSnapshot struct {
	AvailabilityZones           []string `xml:"AvailabilityZones>AvailabilityZone"`
	DBClusterSnapshotIdentifier string
	DBClusterIdentifier         string
	SnapshotCreateTime          string `xml:",omitempty"`
	Engine                      string
	AllocatedStorage            int
	Status                      string
	Port                        int
	VpcId                       string
	ClusterCreateTime           string
	MasterUsername              string
	EngineVersion               string
	LicenseModel                string
	SnapshotType                string
	PercentProgress             int
	StorageEncrypted            bool
	DBClusterSnapshotArn        string
	TagList                     []xmlTag `xml:"TagList>Tag"`
	StorageType                 string   `xml:",omitempty"`
}

func snapshotStatus(o *store.Object) (string, int) {
	switch {
	case o.Deleting:
		return "deleting", 100
	case o.Phase == store.PhaseActive:
		return "available", 100
	case o.Phase == store.PhaseFailed:
		return "failed", 0
	default:
		return "creating", 0
	}
}

func (s *service) dbSnapshot(o *store.Object) xmlDBSnapshot {
	var spec model.DBSnapshotSpec
	o.DecodeSpec(&spec)
	status, progress := snapshotStatus(o)
	x := xmlDBSnapshot{
		DBSnapshotIdentifier: o.ID, DBInstanceIdentifier: spec.Source, Engine: spec.Engine,
		AllocatedStorage: spec.AllocatedStorage, Status: status, Port: spec.Port, AvailabilityZone: spec.AvailabilityZone,
		VpcId: spec.VPCID, InstanceCreateTime: spec.SourceCreatedAt, MasterUsername: spec.MasterUsername,
		EngineVersion: spec.EngineVersion, LicenseModel: licenseModel(spec.Engine), SnapshotType: spec.Type,
		PercentProgress: progress, StorageType: spec.StorageType, DBSnapshotArn: spec.ARN, Encrypted: spec.StorageEncrypted,
		DbiResourceId: "db-" + strings.ToUpper(o.ID), TagList: tagList(o.Tags), SnapshotTarget: "region",
	}
	if status == "available" {
		x.SnapshotCreateTime, x.OriginalSnapshotCreateTime = spec.CreatedAt, spec.CreatedAt
	}
	return x
}

func (s *service) clusterSnapshot(o *store.Object) xmlDBClusterSnapshot {
	var spec model.DBSnapshotSpec
	o.DecodeSpec(&spec)
	status, progress := snapshotStatus(o)
	x := xmlDBClusterSnapshot{
		AvailabilityZones: []string{s.id.Region + "a"}, DBClusterSnapshotIdentifier: o.ID, DBClusterIdentifier: spec.Source,
		Engine: spec.Engine, Status: status, Port: spec.Port, VpcId: spec.VPCID, ClusterCreateTime: spec.SourceCreatedAt,
		MasterUsername: spec.MasterUsername, EngineVersion: spec.EngineVersion, LicenseModel: "docdb",
		SnapshotType: spec.Type, PercentProgress: progress, DBClusterSnapshotArn: spec.ARN, TagList: tagList(o.Tags),
		StorageEncrypted: spec.StorageEncrypted,
	}
	if status == "available" {
		x.SnapshotCreateTime = spec.CreatedAt
	}
	return x
}

// SnapshotOfInstance is the snapshot spec of an RDS instance.
func SnapshotOfInstance(id aws.Identity, snapshot, instance string, spec model.DBInstanceSpec, typ string) model.DBSnapshotSpec {
	return model.DBSnapshotSpec{
		ARN: id.ARN("rds", "snapshot:"+snapshot), Source: instance, Engine: spec.Engine, EngineVersion: spec.EngineVersion,
		Type: typ, MasterUsername: spec.MasterUsername, MasterPassword: spec.MasterPassword, DBName: spec.DBName,
		Port: spec.Port, VPCID: spec.VPCID, SubnetGroup: spec.SubnetGroup, Class: spec.Class,
		AllocatedStorage: spec.AllocatedStorage, StorageType: spec.StorageType, AvailabilityZone: spec.AvailabilityZone,
		StorageEncrypted: spec.StorageEncrypted, KMSKeyID: spec.KMSKeyID,
		SourceCreatedAt: spec.CreatedAt, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// SnapshotOfCluster is the snapshot spec of a DocumentDB cluster.
func SnapshotOfCluster(id aws.Identity, snapshot, cluster string, spec model.DBClusterSpec, typ string) model.DBSnapshotSpec {
	return model.DBSnapshotSpec{
		ARN: id.ARN("rds", "cluster-snapshot:"+snapshot), Source: cluster, Engine: spec.Engine, EngineVersion: spec.EngineVersion,
		Type: typ, MasterUsername: spec.MasterUsername, MasterPassword: spec.MasterPassword, Port: spec.Port,
		VPCID: spec.VPCID, SubnetGroup: spec.SubnetGroup, StorageType: spec.StorageType,
		StorageEncrypted: spec.StorageEncrypted, KMSKeyID: spec.KMSKeyID,
		SourceCreatedAt: spec.CreatedAt, CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

func (s *service) newSnapshot(kind, id string, spec model.DBSnapshotSpec, tags map[string]string) (*store.Object, error) {
	if !identifier.MatchString(id) || len(id) > 255 {
		return nil, invalid("Invalid snapshot identifier: %s", id)
	}
	o, err := s.store.Create(kind, strings.ToLower(id), spec.Source, spec, tags)
	if err != nil {
		if alreadyExists(err) {
			code := "DBSnapshotAlreadyExists"
			if kind == model.KindDBClusterSnapshot {
				code = "DBClusterSnapshotAlreadyExistsFault"
			}
			return nil, fault(code, http.StatusBadRequest, "Cannot create the snapshot because a snapshot with the identifier %s already exists.", id)
		}
		return nil, err
	}
	return o, nil
}

func snapshotNotFound(kind, id string) error {
	if kind == model.KindDBClusterSnapshot {
		return fault("DBClusterSnapshotNotFoundFault", http.StatusNotFound, "DBClusterSnapshot %s not found.", id)
	}
	return fault("DBSnapshotNotFound", http.StatusNotFound, "DBSnapshot %s not found.", id)
}

func (s *service) getSnapshot(kind, id string) (*store.Object, model.DBSnapshotSpec, error) {
	var spec model.DBSnapshotSpec
	o, err := s.store.Get(kind, strings.ToLower(id))
	if err != nil {
		return nil, spec, snapshotNotFound(kind, id)
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

type dbSnapshotResult struct {
	XMLName    xml.Name      `xml:"Result"`
	DBSnapshot xmlDBSnapshot `xml:"DBSnapshot"`
}

type dbClusterSnapshotResult struct {
	XMLName           xml.Name             `xml:"Result"`
	DBClusterSnapshot xmlDBClusterSnapshot `xml:"DBClusterSnapshot"`
}

func (s *service) createDBSnapshot(ctx context.Context, p aws.Params) (any, error) {
	src, err := s.get(model.KindDBInstance, p.String("DBInstanceIdentifier"))
	if err != nil {
		return nil, err
	}
	var spec model.DBInstanceSpec
	src.DecodeSpec(&spec)
	if spec.Cluster != "" {
		return nil, fault("InvalidDBInstanceState", http.StatusBadRequest, "DocumentDB instances are snapshotted with their cluster.")
	}
	if src.Deleting {
		return nil, fault("InvalidDBInstanceState", http.StatusBadRequest, "Instance %s is being deleted.", src.ID)
	}
	snap, err := p.Required("DBSnapshotIdentifier")
	if err != nil {
		return nil, err
	}
	tags := p.Tags("Tags")
	if spec.CopyTagsToSnapshot && len(tags) == 0 {
		tags = src.Tags
	}
	o, err := s.newSnapshot(model.KindDBSnapshot, snap, SnapshotOfInstance(s.id, strings.ToLower(snap), src.ID, spec, "manual"), tags)
	if err != nil {
		return nil, err
	}
	return dbSnapshotResult{DBSnapshot: s.dbSnapshot(o)}, nil
}

func (s *service) createDBClusterSnapshot(ctx context.Context, p aws.Params) (any, error) {
	src, err := s.get(model.KindDBCluster, p.String("DBClusterIdentifier"))
	if err != nil {
		return nil, err
	}
	if src.Deleting {
		return nil, fault("InvalidDBClusterStateFault", http.StatusBadRequest, "Cluster %s is being deleted.", src.ID)
	}
	var spec model.DBClusterSpec
	src.DecodeSpec(&spec)
	snap, err := p.Required("DBClusterSnapshotIdentifier")
	if err != nil {
		return nil, err
	}
	o, err := s.newSnapshot(model.KindDBClusterSnapshot, snap, SnapshotOfCluster(s.id, strings.ToLower(snap), src.ID, spec, "manual"), p.Tags("Tags"))
	if err != nil {
		return nil, err
	}
	return dbClusterSnapshotResult{DBClusterSnapshot: s.clusterSnapshot(o)}, nil
}

type dbSnapshotsResult struct {
	XMLName     xml.Name        `xml:"Result"`
	DBSnapshots []xmlDBSnapshot `xml:"DBSnapshots>DBSnapshot"`
}

type dbClusterSnapshotsResult struct {
	XMLName            xml.Name               `xml:"Result"`
	DBClusterSnapshots []xmlDBClusterSnapshot `xml:"DBClusterSnapshots>DBClusterSnapshot"`
}

// selectSnapshots applies the describe calls' identifier, source, type
// and filters.
func (s *service) selectSnapshots(kind string, p aws.Params, idKey, sourceKey, sourceFilter string) ([]*store.Object, error) {
	if id := p.String(idKey); id != "" {
		o, _, err := s.getSnapshot(kind, id)
		if err != nil {
			return nil, err
		}
		return []*store.Object{o}, nil
	}
	objs, err := s.store.List(kind)
	if err != nil {
		return nil, err
	}
	sort.Slice(objs, func(i, j int) bool { return objs[i].ID < objs[j].ID })
	var out []*store.Object
	fs := filters(p)
	for _, o := range objs {
		var spec model.DBSnapshotSpec
		o.DecodeSpec(&spec)
		if src := p.String(sourceKey); src != "" && !strings.EqualFold(src, spec.Source) {
			continue
		}
		if t := p.String("SnapshotType"); t != "" && t != spec.Type {
			continue
		}
		ok, err := aws.Match(fs, map[string][]string{sourceFilter: {spec.Source}, "snapshot-type": {spec.Type}, "engine": {spec.Engine}}, nil)
		if err != nil {
			return nil, invalid("%s", err)
		}
		if ok {
			out = append(out, o)
		}
	}
	return out, nil
}

func (s *service) describeDBSnapshots(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.selectSnapshots(model.KindDBSnapshot, p, "DBSnapshotIdentifier", "DBInstanceIdentifier", "db-instance-id")
	if err != nil {
		return nil, err
	}
	out := dbSnapshotsResult{DBSnapshots: []xmlDBSnapshot{}}
	for _, o := range objs {
		out.DBSnapshots = append(out.DBSnapshots, s.dbSnapshot(o))
	}
	return out, nil
}

func (s *service) describeDBClusterSnapshots(ctx context.Context, p aws.Params) (any, error) {
	objs, err := s.selectSnapshots(model.KindDBClusterSnapshot, p, "DBClusterSnapshotIdentifier", "DBClusterIdentifier", "db-cluster-id")
	if err != nil {
		return nil, err
	}
	out := dbClusterSnapshotsResult{DBClusterSnapshots: []xmlDBClusterSnapshot{}}
	for _, o := range objs {
		out.DBClusterSnapshots = append(out.DBClusterSnapshots, s.clusterSnapshot(o))
	}
	return out, nil
}

func (s *service) deleteDBSnapshot(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.getSnapshot(model.KindDBSnapshot, p.String("DBSnapshotIdentifier"))
	if err != nil {
		return nil, err
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return dbSnapshotResult{DBSnapshot: s.dbSnapshot(o)}, nil
}

func (s *service) deleteDBClusterSnapshot(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.getSnapshot(model.KindDBClusterSnapshot, p.String("DBClusterSnapshotIdentifier"))
	if err != nil {
		return nil, err
	}
	if err := s.store.MarkDeleting(o.Kind, o.ID); err != nil {
		return nil, err
	}
	o, _ = s.store.Get(o.Kind, o.ID)
	return dbClusterSnapshotResult{DBClusterSnapshot: s.clusterSnapshot(o)}, nil
}

// availableSnapshot finds a snapshot a restore can use.
func (s *service) availableSnapshot(kind, id string) (model.DBSnapshotSpec, string, error) {
	o, spec, err := s.getSnapshot(kind, id)
	if err != nil {
		return spec, "", err
	}
	if o.Phase != store.PhaseActive || o.Deleting {
		code := "InvalidDBSnapshotState"
		if kind == model.KindDBClusterSnapshot {
			code = "InvalidDBClusterSnapshotStateFault"
		}
		return spec, "", fault(code, http.StatusBadRequest, "Snapshot %s is not available.", id)
	}
	return spec, o.ID, nil
}

// withDefaults copies p and fills keys it lacks.
func withDefaults(p aws.Params, defaults map[string]string) aws.Params {
	out := aws.Params{}
	for k, v := range p {
		out[k] = v
	}
	for k, v := range defaults {
		if v != "" && !out.Has(k) {
			out[k] = v
		}
	}
	return out
}

// restoreDBInstanceFromDBSnapshot creates an instance like the snapshot's
// source, which loads the dump once it is up.
func (s *service) restoreDBInstanceFromDBSnapshot(ctx context.Context, p aws.Params) (any, error) {
	snap, snapID, err := s.availableSnapshot(model.KindDBSnapshot, p.String("DBSnapshotIdentifier"))
	if err != nil {
		return nil, err
	}
	q := withDefaults(p, map[string]string{
		"Engine": snap.Engine, "EngineVersion": snap.EngineVersion, "DBInstanceClass": snap.Class,
		"MasterUsername": snap.MasterUsername, "MasterUserPassword": snap.MasterPassword, "DBName": snap.DBName,
		"AllocatedStorage": fmt.Sprint(snap.AllocatedStorage), "StorageType": snap.StorageType,
		"DBSubnetGroupName": snap.SubnetGroup, "Port": fmt.Sprint(snap.Port),
	})
	inheritEncryption(q, snap)
	delete(q, "DBSnapshotIdentifier")
	q[restoreFromKey] = snapID
	return s.createInstance(ctx, q)
}

func (s *service) restoreDBClusterFromSnapshot(ctx context.Context, p aws.Params) (any, error) {
	id := p.String("SnapshotIdentifier")
	kind := model.KindDBClusterSnapshot
	if strings.HasPrefix(id, "arn:") {
		id = id[strings.LastIndex(id, ":")+1:]
	}
	snap, snapID, err := s.availableSnapshot(kind, id)
	if err != nil {
		return nil, err
	}
	q := withDefaults(p, map[string]string{
		"Engine": snap.Engine, "EngineVersion": snap.EngineVersion, "MasterUsername": snap.MasterUsername,
		"MasterUserPassword": snap.MasterPassword, "DBSubnetGroupName": snap.SubnetGroup, "Port": fmt.Sprint(snap.Port),
	})
	inheritEncryption(q, snap)
	delete(q, "SnapshotIdentifier")
	q[restoreFromKey] = snapID
	return s.createCluster(ctx, q)
}

// inheritEncryption encrypts a restore as its snapshot was (the restore
// calls take no StorageEncrypted; a cluster restore may name a KMS key).
func inheritEncryption(q aws.Params, snap model.DBSnapshotSpec) {
	if snap.StorageEncrypted {
		q["StorageEncrypted"] = "true"
		if !q.Has("KmsKeyId") && snap.KMSKeyID != "" {
			q["KmsKeyId"] = snap.KMSKeyID
		}
	}
}

// restoreFromKey passes the snapshot of a restore to the create calls; no
// request can carry it.
const restoreFromKey = "\x00RestoreFrom"
