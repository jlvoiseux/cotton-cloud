package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jlvoiseux/cotton-cloud/internal/aws/rds"
	"github.com/jlvoiseux/cotton-cloud/internal/databases"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// registerDatabases registers the reconcilers of RDS instances, DocumentDB
// clusters and ElastiCache replication groups.
func (a *App) registerDatabases() {
	postgres := &databases.Reconciler{Instance: a.Config.Instance, Store: a.Store, Docker: a.Docker,
		Desired: func(o *store.Object) (databases.Desired, error) {
			var s model.DBInstanceSpec
			if err := o.DecodeSpec(&s); err != nil {
				return databases.Desired{}, err
			}
			size, sizeErr := a.dbSize(s.Class, o.Tags)
			e, err := databases.Postgres(s.EngineVersion, s.MasterUsername, s.MasterPassword, s.DBName, s.Port, size.MemoryBytes)
			d := databases.Desired{VPCID: s.VPCID, Service: "rds", Engine: e, Size: size,
				Password: s.MasterPassword, PasswordHistory: s.PasswordHistory,
				Backup:            databases.PostgresBackup(s.MasterUsername, s.MasterPassword, s.DBName, s.Port),
				Restore:           a.restoreSource(model.KindDBSnapshot, s.RestoreFrom, s.Seed),
				FinalSnapshotKind: model.KindDBSnapshot, FinalSnapshot: s.FinalSnapshot}
			if a.Config.Observability {
				d.Exporter = databases.PostgresExporter(model.DBAddress(o.ID, "rds"), s.Port, s.MasterUsername, s.MasterPassword)
			}
			return d, errors.Join(sizeErr, err)
		}}
	docdbMember := &databases.MemberReconciler{Store: a.Store, ParentKind: model.KindDBCluster,
		Parent: func(o *store.Object) string { return o.Parent }}
	a.Manager.Register(model.KindDBInstance, databases.Choose{Pick: func(o *store.Object) reconcile.Reconciler {
		var s model.DBInstanceSpec
		o.DecodeSpec(&s)
		if s.Cluster != "" {
			return docdbMember
		}
		return postgres
	}})
	a.Manager.Register(model.KindDBCluster, &databases.Reconciler{Instance: a.Config.Instance, Store: a.Store, Docker: a.Docker,
		Desired: func(o *store.Object) (databases.Desired, error) {
			var s model.DBClusterSpec
			if err := o.DecodeSpec(&s); err != nil {
				return databases.Desired{}, err
			}
			size, sizeErr := a.dbSize(a.docdbClass(o.ID), o.Tags)
			e, err := databases.MongoDB(s.EngineVersion, s.MasterUsername, s.MasterPassword, s.Port, size.MemoryBytes)
			d := databases.Desired{VPCID: s.VPCID, Service: "docdb", Engine: e, Size: size,
				Password: s.MasterPassword, PasswordHistory: s.PasswordHistory,
				Backup:            databases.MongoBackup(s.MasterUsername, s.MasterPassword, s.Port),
				Restore:           a.restoreSource(model.KindDBClusterSnapshot, s.RestoreFrom, s.Seed),
				FinalSnapshotKind: model.KindDBClusterSnapshot, FinalSnapshot: s.FinalSnapshot}
			if a.Config.Observability {
				d.Exporter = databases.MongoExporter(model.DBAddress(o.ID, "docdb"), s.Port, s.MasterUsername, s.MasterPassword)
			}
			return d, errors.Join(sizeErr, err)
		}})
	a.Manager.Register(model.KindCacheReplicationGroup, &databases.Reconciler{Instance: a.Config.Instance, Store: a.Store, Docker: a.Docker,
		Desired: func(o *store.Object) (databases.Desired, error) {
			var s model.CacheReplicationGroupSpec
			if err := o.DecodeSpec(&s); err != nil {
				return databases.Desired{}, err
			}
			size, sizeErr := a.dbSize(s.NodeType, o.Tags)
			e, err := databases.Valkey(s.Engine, s.EngineVersion, s.AuthToken, s.Port, size.MemoryBytes, o.Tags[model.TagMaxMemoryPolicy])
			d := databases.Desired{VPCID: s.VPCID, Service: "cache", Engine: e, Size: size}
			if a.Config.Observability {
				d.Exporter = databases.ValkeyExporter(model.DBAddress(o.ID, "cache"), s.Port, s.AuthToken)
			}
			return d, errors.Join(sizeErr, err)
		}})
}

// snapshotBackup is the dump tool of a snapshot's engine.
func snapshotBackup(spec model.DBSnapshotSpec) databases.Backup {
	if spec.Engine == "docdb" {
		return databases.MongoBackup(spec.MasterUsername, spec.MasterPassword, spec.Port)
	}
	return databases.PostgresBackup(spec.MasterUsername, spec.MasterPassword, spec.DBName, spec.Port)
}

func (a *App) registerSnapshots() {
	for kind, source := range map[string]string{model.KindDBSnapshot: model.KindDBInstance, model.KindDBClusterSnapshot: model.KindDBCluster} {
		a.Manager.Register(kind, &databases.SnapshotReconciler{Store: a.Store, Docker: a.Docker,
			Dir: a.snapshotsDir(), SourceKind: source, Backup: snapshotBackup})
	}
}

func (a *App) snapshotsDir() string { return filepath.Join(a.Config.DataDir, "snapshots") }

// restoreSource is the dump a new database loads: the snapshot it was
// restored from, or its seed (a snapshot, or a file on the Mac).
func (a *App) restoreSource(snapshotKind, restoreFrom, seed string) *databases.Restore {
	if restoreFrom == "" {
		if seed == "" {
			return nil
		}
		id, ok := strings.CutPrefix(seed, "snapshot:")
		if !ok {
			file, err := seedFile(a.Config.SeedDir, seed)
			return &databases.Restore{ID: "seed:" + seed, File: file, Err: err}
		}
		restoreFrom = id
	}
	r := &databases.Restore{ID: restoreFrom}
	o, err := a.Store.Get(snapshotKind, restoreFrom)
	switch {
	case err != nil:
		r.Err = err
	case o.Phase == store.PhaseFailed:
		r.Err = fmt.Errorf("the snapshot failed: %s", o.Message)
	case o.Phase == store.PhaseActive:
		var spec model.DBSnapshotSpec
		o.DecodeSpec(&spec)
		var st model.DBSnapshotStatus
		o.DecodeStatus(&st)
		r.File, r.Password = st.File, spec.MasterPassword
	}
	return r
}

// seedFile resolves a seed tag's file, which must be in the seed
// directory: any client of the API, so any container on the Mac, can set
// the tag, and the file ends up in a database it holds the password of. A
// relative name is taken in the directory; symbolic links are followed
// before the check.
func seedFile(dir, seed string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("seed directory %s: %w (create it and put seed files there)", dir, err)
	}
	path := seed
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("seed %s: %w", seed, err)
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("seed %s is outside the seed directory %s (-seed-dir)", seed, dir)
	}
	if fi, err := os.Stat(real); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("seed %s is not a file", seed)
	}
	return real, nil
}

// dbSize is a database container's cap: its class's memory, scaled, or
// what its tags say.
func (a *App) dbSize(class string, tags map[string]string) (model.Resources, error) {
	r, err := model.DBClass(class)
	if err != nil {
		return model.Resources{}, err
	}
	return model.Scaled(r, a.Config.MemoryScale, tags, a.vmCPUs())
}

// docdbClass is the largest instance class of a DocumentDB cluster: its
// one container serves every instance.
func (a *App) docdbClass(cluster string) string {
	class, best := "db.t4g.medium", int64(0)
	members, _ := rds.ClusterMembers(a.Store, cluster)
	for _, m := range members {
		var s model.DBInstanceSpec
		m.DecodeSpec(&s)
		if r, err := model.DBClass(s.Class); err == nil && r.MemoryBytes > best {
			class, best = s.Class, r.MemoryBytes
		}
	}
	return class
}

// databaseEndpoints lists every running database, keyed "<kind>/<id>":
// Host is 127.0.0.1:<published port> for the Mac, Network the address
// pods and containers on its VPC use.
func (a *App) databaseEndpoints() map[string]Endpoint {
	out := map[string]Endpoint{}
	for _, kind := range []string{model.KindDBInstance, model.KindDBCluster, model.KindCacheReplicationGroup} {
		objs, _ := a.Store.List(kind)
		for _, o := range objs {
			var s model.DBStatus
			o.DecodeStatus(&s)
			if s.HostPort == 0 {
				continue // DocumentDB instances: their cluster is listed
			}
			out[kind+"/"+o.ID] = Endpoint{
				Host:    fmt.Sprintf("127.0.0.1:%d", s.HostPort),
				Network: fmt.Sprintf("%s:%d", s.Address, s.Port),
				Ready:   o.Phase == store.PhaseActive,
			}
		}
	}
	return out
}
