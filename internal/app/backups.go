package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/aws/rds"
	"github.com/jlvoiseux/cotton_cloud/internal/databases"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// AutomatedSnapshots takes a daily snapshot of every running database
// whose backup retention period is above zero, and deletes automated
// snapshots older than that period, as RDS does.
func AutomatedSnapshots(st *store.Store, id aws.Identity, now time.Time) {
	type source struct {
		kind, snapKind string
		retention      int
		spec           func(snap string) model.DBSnapshotSpec
	}
	var sources []struct {
		o *store.Object
		source
	}
	instances, _ := st.List(model.KindDBInstance)
	for _, o := range instances {
		var s model.DBInstanceSpec
		o.DecodeSpec(&s)
		if s.Cluster != "" {
			continue // DocumentDB members: their cluster is snapshotted
		}
		id, o := id, o
		sources = append(sources, struct {
			o *store.Object
			source
		}{o, source{model.KindDBInstance, model.KindDBSnapshot, s.BackupRetention, func(snap string) model.DBSnapshotSpec {
			return rds.SnapshotOfInstance(id, snap, o.ID, s, "automated")
		}}})
	}
	clusters, _ := st.List(model.KindDBCluster)
	for _, o := range clusters {
		var s model.DBClusterSpec
		o.DecodeSpec(&s)
		id, o := id, o
		sources = append(sources, struct {
			o *store.Object
			source
		}{o, source{model.KindDBCluster, model.KindDBClusterSnapshot, s.BackupRetention, func(snap string) model.DBSnapshotSpec {
			return rds.SnapshotOfCluster(id, snap, o.ID, s, "automated")
		}}})
	}
	for _, src := range sources {
		if src.o.Deleting {
			continue
		}
		snaps, _ := st.ListChildren(src.snapKind, src.o.ID)
		var latest time.Time
		for _, sn := range snaps {
			var spec model.DBSnapshotSpec
			sn.DecodeSpec(&spec)
			if spec.Type != "automated" || sn.Deleting {
				continue
			}
			created, _ := time.Parse(time.RFC3339, spec.CreatedAt)
			if now.Sub(created) > time.Duration(src.retention)*24*time.Hour {
				st.MarkDeleting(sn.Kind, sn.ID)
				continue
			}
			if created.After(latest) {
				latest = created
			}
		}
		if src.retention <= 0 || src.o.Phase != store.PhaseActive || now.Sub(latest) < 24*time.Hour {
			continue
		}
		snap := databases.AutomatedID(src.o.ID, now)
		spec := src.spec(snap)
		spec.CreatedAt = now.UTC().Format(time.RFC3339)
		if _, err := st.Create(src.snapKind, snap, src.o.ID, spec, src.o.Tags); err != nil && !strings.Contains(err.Error(), "exists") {
			slog.Warn("automated snapshot", "database", src.o.ID, "error", err)
		}
	}
}

func (a *App) runAutomatedSnapshots(ctx context.Context) {
	id := aws.Identity{AccountID: a.Config.AccountID, Region: a.Config.Region, Partition: "aws"}
	for {
		AutomatedSnapshots(a.Store, id, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// SnapshotInfo is a snapshot as /_cotton/snapshots lists it.
type SnapshotInfo struct {
	Kind   string                 `json:"kind"`
	ID     string                 `json:"id"`
	Phase  string                 `json:"phase"`
	Spec   model.DBSnapshotSpec   `json:"spec"`
	Status model.DBSnapshotStatus `json:"status"`
}

// snapshotsHandler serves GET /_cotton/snapshots, GET
// /_cotton/snapshots/{kind}/{id}/dump (the dump) and PUT
// /_cotton/snapshots/{kind}/{id} (an import: the spec in the
// X-Cotton-Snapshot header as JSON, the dump as the body).
func (a *App) snapshotsHandler() http.Handler {
	mux := http.NewServeMux()
	kinds := map[string]bool{model.KindDBSnapshot: true, model.KindDBClusterSnapshot: true}
	mux.HandleFunc("GET /_cotton/snapshots", func(w http.ResponseWriter, r *http.Request) {
		out := []SnapshotInfo{}
		for kind := range kinds {
			objs, err := a.Store.List(kind)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			for _, o := range objs {
				info := SnapshotInfo{Kind: o.Kind, ID: o.ID, Phase: o.Phase}
				o.DecodeSpec(&info.Spec)
				o.DecodeStatus(&info.Status)
				info.Spec.MasterPassword = "" // not over the wire twice: the import sends it
				out = append(out, info)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /_cotton/snapshots/{kind}/{id}/dump", func(w http.ResponseWriter, r *http.Request) {
		o, err := a.Store.Get(r.PathValue("kind"), r.PathValue("id"))
		if err != nil || !kinds[o.Kind] || o.Phase != store.PhaseActive {
			http.Error(w, "no available snapshot "+r.PathValue("id"), http.StatusNotFound)
			return
		}
		var spec model.DBSnapshotSpec
		o.DecodeSpec(&spec)
		var st model.DBSnapshotStatus
		o.DecodeStatus(&st)
		b, _ := json.Marshal(spec)
		w.Header().Set("X-Cotton-Snapshot", string(b))
		http.ServeFile(w, r, st.File)
	})
	mux.HandleFunc("PUT /_cotton/snapshots/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
		kind, id := r.PathValue("kind"), r.PathValue("id")
		var spec model.DBSnapshotSpec
		if !kinds[kind] || json.Unmarshal([]byte(r.Header.Get("X-Cotton-Snapshot")), &spec) != nil {
			http.Error(w, "want a snapshot kind and its spec in X-Cotton-Snapshot", http.StatusBadRequest)
			return
		}
		if _, err := a.Store.Get(kind, id); err == nil {
			http.Error(w, "snapshot "+id+" exists", http.StatusConflict)
			return
		}
		sr := &databases.SnapshotReconciler{Dir: a.snapshotsDir()}
		file := sr.File(kind, id, snapshotBackup(spec))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		f, err := os.Create(file)
		if err == nil {
			_, err = io.Copy(f, r.Body)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			os.Remove(file)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		spec.Imported = true
		if _, err := a.Store.Create(kind, id, spec.Source, spec, nil); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})
	return mux
}
