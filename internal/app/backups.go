package app

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/rds"
	"github.com/jlvoiseux/cotton-cloud/internal/databases"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// AutomatedSnapshots takes a daily snapshot of every running database
// whose backup retention period is above zero, and deletes automated
// snapshots older than that period, as RDS does.
func AutomatedSnapshots(st *store.Store, id aws.Identity, now time.Time) {
	instances, _ := st.List(model.KindDBInstance)
	for _, o := range instances {
		var s model.DBInstanceSpec
		o.DecodeSpec(&s)
		if s.Cluster != "" {
			continue // DocumentDB members: their cluster is snapshotted
		}
		automate(st, o, model.KindDBSnapshot, s.BackupRetention, now, func(snap string) model.DBSnapshotSpec {
			return rds.SnapshotOfInstance(id, snap, o.ID, s, "automated")
		})
	}
	clusters, _ := st.List(model.KindDBCluster)
	for _, o := range clusters {
		var s model.DBClusterSpec
		o.DecodeSpec(&s)
		automate(st, o, model.KindDBClusterSnapshot, s.BackupRetention, now, func(snap string) model.DBSnapshotSpec {
			return rds.SnapshotOfCluster(id, snap, o.ID, s, "automated")
		})
	}
}

// automate expires a database's automated snapshots past retention days,
// and takes one if the latest is a day old.
func automate(st *store.Store, o *store.Object, snapKind string, retention int, now time.Time, spec func(snap string) model.DBSnapshotSpec) {
	if o.Deleting {
		return
	}
	snaps, _ := st.ListChildren(snapKind, o.ID)
	var latest time.Time
	for _, sn := range snaps {
		var s model.DBSnapshotSpec
		sn.DecodeSpec(&s)
		if s.Type != "automated" || sn.Deleting {
			continue
		}
		created, _ := time.Parse(time.RFC3339, s.CreatedAt)
		if now.Sub(created) > time.Duration(retention)*24*time.Hour {
			st.MarkDeleting(sn.Kind, sn.ID)
			continue
		}
		if created.After(latest) {
			latest = created
		}
	}
	if retention <= 0 || o.Phase != store.PhaseActive || now.Sub(latest) < 24*time.Hour {
		return
	}
	snap := databases.AutomatedID(o.ID, now)
	s := spec(snap)
	s.CreatedAt = now.UTC().Format(time.RFC3339)
	var exists *apierr.AlreadyExistsError
	if _, err := st.Create(snapKind, snap, o.ID, s, o.Tags); err != nil && !errors.As(err, &exists) {
		slog.Warn("automated snapshot", "database", o.ID, "error", err)
	}
}

// snapshotID is an identifier as RDS accepts it for a manual snapshot.
var snapshotID = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{0,254}$`)

// snapshotsHandler serves GET /_cotton/snapshots/{kind}/{id}/dump (the
// dump) and PUT
// /_cotton/snapshots/{kind}/{id} (an import: the spec in the
// X-Cotton-Snapshot header as JSON, the dump as the body).
func (a *App) snapshotsHandler() http.Handler {
	mux := http.NewServeMux()
	kinds := map[string]bool{model.KindDBSnapshot: true, model.KindDBClusterSnapshot: true}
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
		// Both name a file on the Mac below.
		if !kinds[kind] || !snapshotID.MatchString(id) {
			http.Error(w, "want a snapshot kind and a snapshot identifier", http.StatusBadRequest)
			return
		}
		var spec model.DBSnapshotSpec
		if json.Unmarshal([]byte(r.Header.Get("X-Cotton-Snapshot")), &spec) != nil {
			http.Error(w, "want the snapshot's spec in X-Cotton-Snapshot", http.StatusBadRequest)
			return
		}
		if _, err := a.Store.Get(kind, id); err == nil {
			http.Error(w, "snapshot "+id+" exists", http.StatusConflict)
			return
		}
		sr := &databases.SnapshotReconciler{Dir: a.snapshotsDir()}
		file := sr.File(kind, id, snapshotBackup(spec))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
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
