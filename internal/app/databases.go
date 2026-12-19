package app

import (
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/databases"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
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
			e, err := databases.Postgres(s.EngineVersion, s.MasterUsername, s.MasterPassword, s.DBName, s.Port)
			d := databases.Desired{VPCID: s.VPCID, Service: "rds", Engine: e}
			if a.Config.Observability {
				d.Exporter = databases.PostgresExporter(model.DBAddress(o.ID, "rds"), s.Port, s.MasterUsername, s.MasterPassword)
			}
			return d, err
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
			e, err := databases.MongoDB(s.EngineVersion, s.MasterUsername, s.MasterPassword, s.Port)
			d := databases.Desired{VPCID: s.VPCID, Service: "docdb", Engine: e}
			if a.Config.Observability {
				d.Exporter = databases.MongoExporter(model.DBAddress(o.ID, "docdb"), s.Port, s.MasterUsername, s.MasterPassword)
			}
			return d, err
		}})
	a.Manager.Register(model.KindCacheReplicationGroup, &databases.Reconciler{Instance: a.Config.Instance, Store: a.Store, Docker: a.Docker,
		Desired: func(o *store.Object) (databases.Desired, error) {
			var s model.CacheReplicationGroupSpec
			if err := o.DecodeSpec(&s); err != nil {
				return databases.Desired{}, err
			}
			e, err := databases.Valkey(s.Engine, s.EngineVersion, s.AuthToken, s.Port)
			d := databases.Desired{VPCID: s.VPCID, Service: "cache", Engine: e}
			if a.Config.Observability {
				d.Exporter = databases.ValkeyExporter(model.DBAddress(o.ID, "cache"), s.Port, s.AuthToken)
			}
			return d, err
		}})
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
