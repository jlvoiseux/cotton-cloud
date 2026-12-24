package databases

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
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

// PostgresBackup dumps every database and role. A restore stops at the
// first error, but for the master user and its database (dbName, or the
// user's name): the new instance has them already, so their CREATE
// statements are left out.
func PostgresBackup(user, password, dbName string, port int) Backup {
	p := strconv.Itoa(port)
	env := "PGPASSWORD=" + shellQuote(password) + " "
	if dbName == "" {
		dbName = user // the image's default database
	}
	skip := "awk -v r1=" + shellQuote("CREATE ROLE "+user+";") + " -v r2=" + shellQuote("CREATE ROLE "+quoteIdent(user)+";") +
		" -v d1=" + shellQuote("CREATE DATABASE "+dbName+" ") + " -v d2=" + shellQuote("CREATE DATABASE "+quoteIdent(dbName)+" ") +
		` '$0 != r1 && $0 != r2 && index($0, d1) != 1 && index($0, d2) != 1' ` + RestorePath
	return Backup{
		Dump: []string{"sh", "-c", env + "pg_dumpall -p " + p + " -U " + shellQuote(user) + " -f " + DumpPath},
		Restore: []string{"sh", "-c", "set -o pipefail; " + skip + " | " + env +
			// In the instance's database: a plain SQL seed lands there, and a
			// pg_dumpall dump switches databases itself.
			"psql -q -v ON_ERROR_STOP=1 -p " + p + " -U " + shellQuote(user) + " -d " + shellQuote(dbName) + " >/dev/null"},
		Ext: "sql",
	}
}

// MongoBackup dumps every database as a gzipped archive.
func MongoBackup(user, password string, port int) Backup {
	auth := " --port " + strconv.Itoa(port) + " -u " + shellQuote(user) + " -p " + shellQuote(password) + " --authenticationDatabase admin"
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
	Err  error  // why the dump cannot be loaded (a seed outside the seed directory)
	// Password is the master password in the dump, if known: loading it
	// sets the database back to it.
	Password string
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
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return 0, err
	}
	tmp := file + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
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

// maxSnapshotFailures is the number of failed dumps after which a snapshot
// fails for good, rather than holding up its database's deletion.
const maxSnapshotFailures = 5

func (r *SnapshotReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var status model.DBSnapshotStatus
	o.DecodeStatus(&status)
	if status.Failures >= maxSnapshotFailures {
		return reconcile.Outcome{Phase: store.PhaseFailed, Status: status, Message: o.Message}, nil
	}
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
	final := src.Deleting && srcStatus.Container != ""
	if (src.Phase != store.PhaseActive && !final) || srcStatus.Container == "" {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	if final {
		// The final snapshot of a database stopped with its environment:
		// started for the dump, removed after.
		if err := r.Docker.StartContainer(ctx, srcStatus.Container); err != nil {
			return r.failed(status, err)
		}
	}
	size, err := TakeSnapshot(ctx, r.Docker, srcStatus.Container, b, file)
	if err != nil {
		return r.failed(status, err)
	}
	return reconcile.Outcome{Status: model.DBSnapshotStatus{File: file, SizeBytes: size}}, nil
}

// failed counts a failed dump; after maxSnapshotFailures the snapshot
// fails for good.
func (r *SnapshotReconciler) failed(status model.DBSnapshotStatus, err error) (reconcile.Outcome, error) {
	status.Failures++
	if status.Failures >= maxSnapshotFailures {
		return reconcile.Outcome{Phase: store.PhaseFailed, Status: status,
			Message: fmt.Sprintf("gave up after %d failed dumps: %v", status.Failures, err)}, nil
	}
	return reconcile.Outcome{Status: status}, err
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
// still to be taken, or an error if it cannot be: the database stays
// until the snapshot is deleted.
func waitForFinal(st *store.Store, kind, final string) (bool, error) {
	if final == "" {
		return false, nil
	}
	o, err := st.Get(kind, final)
	if err != nil {
		return false, nil // deleted meanwhile
	}
	var status model.DBSnapshotStatus
	o.DecodeStatus(&status)
	switch {
	case o.Phase == store.PhaseActive:
		return false, nil
	case o.Phase == store.PhaseFailed || status.Failures >= maxSnapshotFailures:
		return false, fmt.Errorf("the final snapshot %s failed (%s); delete it to delete the database without one", final, o.Message)
	}
	return true, nil
}
