package databases

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Backup dumps and restores a database from inside its container. Dumps
// are logical (pg_dumpall, mongodump), so they restore into any version
// the engine reads.
type Backup struct {
	Dump    []string // writes DumpPath
	Restore []string // reads RestorePath
	Ext     string
}

// Paths inside the container.
const (
	DumpPath    = "/tmp/cotton-snapshot"
	RestorePath = "/tmp/cotton-restore"
)

// PostgresBackup dumps every database and role. A restore into a new
// instance reports the roles and databases it already has, harmlessly.
func PostgresBackup(user, password string) Backup {
	env := "PGPASSWORD='" + strings.ReplaceAll(password, "'", `'\''`) + "' "
	return Backup{
		Dump:    []string{"sh", "-c", env + "pg_dumpall -U " + shellQuote(user) + " -f " + DumpPath},
		Restore: []string{"sh", "-c", env + "psql -q -U " + shellQuote(user) + " -d postgres -f " + RestorePath + " >/dev/null"},
		Ext:     "sql",
	}
}

// MongoBackup dumps every database as a gzipped archive.
func MongoBackup(user, password string) Backup {
	auth := " -u " + shellQuote(user) + " -p " + shellQuote(password) + " --authenticationDatabase admin"
	return Backup{
		Dump:    []string{"sh", "-c", "mongodump --quiet --gzip --archive=" + DumpPath + auth},
		Restore: []string{"sh", "-c", "mongorestore --quiet --gzip --drop --archive=" + RestorePath + auth},
		Ext:     "archive.gz",
	}
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Restore is a dump to load into a database once it is up.
type Restore struct {
	ID   string // what Status.Restored records
	File string // on the Mac
}

// TakeSnapshot dumps a database's container into a file on the Mac.
func TakeSnapshot(ctx context.Context, docker runtime.Docker, container string, b Backup, file string) (int64, error) {
	code, out, err := docker.Exec(ctx, container, b.Dump)
	if err != nil {
		return 0, err
	}
	if code != 0 {
		return 0, fmt.Errorf("dump failed (%d): %s", code, strings.TrimSpace(out))
	}
	defer docker.Exec(ctx, container, []string{"rm", "-f", DumpPath})
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return 0, err
	}
	tmp := file + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	if err := docker.CopyFrom(ctx, container, DumpPath, f); err != nil {
		f.Close()
		os.Remove(tmp)
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	info, err := os.Stat(tmp)
	if err != nil {
		return 0, err
	}
	return info.Size(), os.Rename(tmp, file)
}

// LoadDump copies a dump into a container and restores it.
func LoadDump(ctx context.Context, docker runtime.Docker, container string, b Backup, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := docker.CopyTo(ctx, container, filepath.Dir(RestorePath), filepath.Base(RestorePath), f, info.Size()); err != nil {
		return err
	}
	defer docker.Exec(ctx, container, []string{"rm", "-f", RestorePath})
	code, out, err := docker.Exec(ctx, container, b.Restore)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("restore failed (%d): %s", code, strings.TrimSpace(out))
	}
	return nil
}

// SnapshotReconciler takes snapshots: the dump of the source database
// while its container runs, into Dir on the Mac.
type SnapshotReconciler struct {
	Store  *store.Store
	Docker runtime.Docker
	Dir    string
	// SourceKind is the kind of the snapshots' databases.
	SourceKind string
	// Backup is the tool for a snapshot.
	Backup func(spec model.DBSnapshotSpec) Backup
}

var _ reconcile.Reconciler = (*SnapshotReconciler)(nil)

// File is where a snapshot's dump goes.
func (r *SnapshotReconciler) File(kind, id string, b Backup) string {
	return filepath.Join(r.Dir, kind, strings.ReplaceAll(id, ":", "_")+"."+b.Ext)
}

func (r *SnapshotReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var status model.DBSnapshotStatus
	o.DecodeStatus(&status)
	if status.File != "" {
		if _, err := os.Stat(status.File); err == nil {
			return reconcile.Outcome{Status: status}, nil
		}
		return reconcile.Outcome{}, fmt.Errorf("the dump %s is gone", status.File)
	}
	var spec model.DBSnapshotSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return reconcile.Outcome{}, err
	}
	b := r.Backup(spec)
	file := r.File(o.Kind, o.ID, b)
	if spec.Imported {
		info, err := os.Stat(file)
		if err != nil {
			return reconcile.Outcome{}, fmt.Errorf("imported snapshot: %w", err)
		}
		return reconcile.Outcome{Status: model.DBSnapshotStatus{File: file, SizeBytes: info.Size()}}, nil
	}
	src, err := r.Store.Get(r.SourceKind, spec.Source)
	if err != nil {
		return reconcile.Outcome{}, fmt.Errorf("source %s is gone before the snapshot was taken", spec.Source)
	}
	var srcStatus model.DBStatus
	src.DecodeStatus(&srcStatus)
	running := src.Phase == store.PhaseActive || (src.Deleting && srcStatus.Container != "")
	if !running || srcStatus.Container == "" {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	size, err := TakeSnapshot(ctx, r.Docker, srcStatus.Container, b, file)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	return reconcile.Outcome{Status: model.DBSnapshotStatus{File: file, SizeBytes: size}}, nil
}

// Finalize deletes the dump.
func (r *SnapshotReconciler) Finalize(ctx context.Context, o *store.Object) error {
	var status model.DBSnapshotStatus
	o.DecodeStatus(&status)
	if status.File != "" {
		if err := os.Remove(status.File); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// AutomatedID names an automated snapshot as RDS does.
func AutomatedID(source string, t time.Time) string {
	return "rds:" + source + "-" + t.UTC().Format("2006-01-02-15-04")
}

// waitForFinal reports whether a deleted database's final snapshot is
// still to be taken.
func waitForFinal(st *store.Store, kind, final string) (bool, error) {
	if final == "" {
		return false, nil
	}
	o, err := st.Get(kind, final)
	if err != nil {
		return false, nil // deleted meanwhile
	}
	if o.Phase == store.PhaseActive {
		return false, nil
	}
	return true, nil
}
