package databases

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func TestSnapshotAndRestore(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(":memory:")
	defer st.Close()
	docker := runtime.NewFakeDocker()
	dir := t.TempDir()
	st.Create(model.KindVPC, "vpc-1", "", model.VPCSpec{}, nil)
	st.UpdateStatus(model.KindVPC, "vpc-1", store.StatusUpdate{Phase: store.PhaseActive})
	docker.EnsureNetwork(ctx, "t-vpc-1", nil)

	engine, _ := Postgres("17", "admin", "pw", "game", 5432, 0)
	engine.ReadyOutput = ""
	backup := PostgresBackup("admin", "pw", "game", 5432)
	// A plain SQL seed runs in the instance's database.
	if !strings.Contains(backup.Restore[2], "-d 'game'") {
		t.Errorf("restore does not run in the instance's database: %s", backup.Restore[2])
	}
	var restore *Restore
	var final string
	r := &Reconciler{Instance: "t", Store: st, Docker: docker, Desired: func(*store.Object) (Desired, error) {
		return Desired{VPCID: "vpc-1", Service: "rds", Engine: engine, Backup: backup, Restore: restore,
			FinalSnapshotKind: model.KindDBSnapshot, FinalSnapshot: final}, nil
	}}
	db, _ := st.Create(model.KindDBInstance, "game-db", "", model.DBInstanceSpec{}, nil)
	out, err := r.Reconcile(ctx, db)
	if err != nil || out.Phase != "" {
		t.Fatalf("%+v %v", out, err)
	}
	st.UpdateStatus(db.Kind, db.ID, store.StatusUpdate{Phase: store.PhaseActive, Status: out.Status})

	// A snapshot: the dump, copied to the Mac.
	sr := &SnapshotReconciler{Store: st, Docker: docker, Dir: dir, SourceKind: model.KindDBInstance,
		Backup: func(model.DBSnapshotSpec) Backup { return backup }}
	docker.Files = map[string][]byte{"t-rds-game-db:" + DumpPath: []byte("CREATE TABLE x;")}
	snap, _ := st.Create(model.KindDBSnapshot, "nightly", "game-db", model.DBSnapshotSpec{Source: "game-db", Engine: "postgres"}, nil)
	sout, err := sr.Reconcile(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	status := sout.Status.(model.DBSnapshotStatus)
	if b, _ := os.ReadFile(status.File); string(b) != "CREATE TABLE x;" || status.SizeBytes != 15 || filepath.Dir(status.File) != filepath.Join(dir, model.KindDBSnapshot) {
		t.Errorf("snapshot %+v", status)
	}
	if cmds := docker.Execs["t-rds-game-db"]; len(cmds) < 2 || cmds[len(cmds)-2][2] != backup.Dump[2] {
		t.Errorf("dump not run: %v", cmds)
	}

	// A restored database loads it once.
	restore = &Restore{ID: "nightly", File: status.File}
	copyDB, _ := st.Create(model.KindDBInstance, "copy", "", model.DBInstanceSpec{}, nil)
	out, err = r.Reconcile(ctx, copyDB)
	if err != nil || out.Status.(model.DBStatus).Restored != "nightly" {
		t.Fatalf("restore %+v %v", out, err)
	}
	if string(docker.Files["t-rds-copy:"+RestorePath]) != "CREATE TABLE x;" {
		t.Errorf("dump not copied in: %v", docker.Files)
	}
	st.UpdateStatus(copyDB.Kind, copyDB.ID, store.StatusUpdate{Phase: store.PhaseActive, Status: out.Status})
	before := len(docker.Execs["t-rds-copy"])
	copyDB, _ = st.Get(copyDB.Kind, copyDB.ID)
	r.Reconcile(ctx, copyDB)
	if len(docker.Execs["t-rds-copy"]) != before+1 { // only the readiness probe
		t.Errorf("restored twice: %v", docker.Execs["t-rds-copy"][before:])
	}

	// A seed refused by the app is never loaded, and the database waits.
	restore = &Restore{ID: "seed:/etc/passwd", Err: errors.New("outside the seed directory")}
	seeded, _ := st.Create(model.KindDBInstance, "seeded", "", model.DBInstanceSpec{}, nil)
	out, err = r.Reconcile(ctx, seeded)
	if err == nil || !strings.Contains(err.Error(), "outside the seed directory") || out.Phase != store.PhasePending {
		t.Errorf("refused seed: %+v %v", out, err)
	}
	if _, ok := docker.Files["t-rds-seeded:"+RestorePath]; ok {
		t.Error("refused seed copied in")
	}

	// Deleting waits for the final snapshot.
	final = "last"
	st.Create(model.KindDBSnapshot, "last", "game-db", model.DBSnapshotSpec{Source: "game-db"}, nil)
	db, _ = st.Get(db.Kind, db.ID)
	if err := r.Finalize(ctx, db); err == nil {
		t.Error("finalized before the final snapshot")
	}
	st.UpdateStatus(model.KindDBSnapshot, "last", store.StatusUpdate{Phase: store.PhaseActive})
	if err := r.Finalize(ctx, db); err != nil {
		t.Error(err)
	}
	if err := sr.Finalize(ctx, snap); err != nil {
		t.Fatal(err)
	}
	snap, _ = st.Get(snap.Kind, snap.ID)
	st.UpdateStatus(snap.Kind, snap.ID, store.StatusUpdate{Status: status})
	snap, _ = st.Get(snap.Kind, snap.ID)
	sr.Finalize(ctx, snap)
	if _, err := os.Stat(status.File); !os.IsNotExist(err) {
		t.Error("dump kept after the snapshot was deleted")
	}
}

func testDB(t *testing.T) (context.Context, *store.Store, *runtime.FakeDocker, *Reconciler, *Restore) {
	ctx := context.Background()
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	docker := runtime.NewFakeDocker()
	st.Create(model.KindVPC, "vpc-1", "", model.VPCSpec{}, nil)
	st.UpdateStatus(model.KindVPC, "vpc-1", store.StatusUpdate{Phase: store.PhaseActive})
	docker.EnsureNetwork(ctx, "t-vpc-1", nil)
	engine, _ := Postgres("17", "admin", "pw", "game", 5432, 0)
	engine.ReadyOutput = ""
	restore := &Restore{}
	r := &Reconciler{Instance: "t", Store: st, Docker: docker, Desired: func(*store.Object) (Desired, error) {
		d := Desired{VPCID: "vpc-1", Service: "rds", Engine: engine, Backup: PostgresBackup("admin", "pw", "game", 5432),
			FinalSnapshotKind: model.KindDBSnapshot, FinalSnapshot: "last"}
		if restore.ID != "" {
			d.Restore = restore
		}
		return d, nil
	}}
	return ctx, st, docker, r, restore
}

// The final snapshot of a database stopped with its environment starts
// it for the dump.
func TestFinalSnapshotOfStoppedDatabase(t *testing.T) {
	ctx, st, docker, r, _ := testDB(t)
	db, _ := st.Create(model.KindDBInstance, "game-db", "", model.DBInstanceSpec{}, nil)
	out, _ := r.Reconcile(ctx, db)
	st.UpdateStatus(db.Kind, db.ID, store.StatusUpdate{Phase: store.PhaseStopped, Status: out.Status})
	docker.Stop("t-rds-game-db")
	st.MarkDeleting(db.Kind, db.ID)

	sr := &SnapshotReconciler{Store: st, Docker: docker, Dir: t.TempDir(), SourceKind: model.KindDBInstance,
		Backup: func(model.DBSnapshotSpec) Backup { return PostgresBackup("admin", "pw", "game", 5432) }}
	docker.Files = map[string][]byte{"t-rds-game-db:" + DumpPath: []byte("dump")}
	snap, _ := st.Create(model.KindDBSnapshot, "last", "game-db", model.DBSnapshotSpec{Source: "game-db"}, nil)
	if out, err := sr.Reconcile(ctx, snap); err != nil || out.Status.(model.DBSnapshotStatus).File == "" {
		t.Fatalf("final snapshot: %+v, %v", out, err)
	}
}

// A final snapshot that cannot be taken fails after a few tries, and
// deleting its database reports it instead of waiting forever.
func TestFinalSnapshotFails(t *testing.T) {
	ctx, st, docker, r, _ := testDB(t)
	db, _ := st.Create(model.KindDBInstance, "game-db", "", model.DBInstanceSpec{}, nil)
	out, _ := r.Reconcile(ctx, db)
	st.UpdateStatus(db.Kind, db.ID, store.StatusUpdate{Phase: store.PhaseActive, Status: out.Status})
	st.MarkDeleting(db.Kind, db.ID)
	db, _ = st.Get(db.Kind, db.ID)

	sr := &SnapshotReconciler{Store: st, Docker: docker, Dir: t.TempDir(), SourceKind: model.KindDBInstance,
		Backup: func(model.DBSnapshotSpec) Backup { return PostgresBackup("admin", "pw", "game", 5432) }}
	docker.ExecFunc = func(_ string, cmd []string) (int, string) {
		if cmd[0] == "sh" {
			return 1, "pg_dumpall: error: connection failed"
		}
		return 0, ""
	}
	snap, _ := st.Create(model.KindDBSnapshot, "last", "game-db", model.DBSnapshotSpec{Source: "game-db"}, nil)
	var phase string
	for i := 0; i < maxSnapshotFailures; i++ {
		snap, _ = st.Get(snap.Kind, snap.ID)
		out, err := sr.Reconcile(ctx, snap)
		phase = out.Phase
		st.UpdateStatus(snap.Kind, snap.ID, store.StatusUpdate{Phase: cmpOr(out.Phase, store.PhasePending), Status: out.Status, Message: out.Message})
		if i < maxSnapshotFailures-1 && (err == nil || r.Finalize(ctx, db) == nil) {
			t.Fatalf("pass %d: %v; finalize must wait", i, err)
		}
	}
	snap, _ = st.Get(snap.Kind, snap.ID)
	if phase != store.PhaseFailed || snap.Message == "" {
		t.Fatalf("snapshot %s: %q", phase, snap.Message)
	}
	if out, err := sr.Reconcile(ctx, snap); err != nil || out.Phase != store.PhaseFailed {
		t.Errorf("failed snapshot retried: %+v, %v", out, err)
	}
	if err := r.Finalize(ctx, db); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Errorf("finalize: %v", err)
	}
	st.Remove(snap.Kind, snap.ID)
	if err := r.Finalize(ctx, db); err != nil {
		t.Errorf("finalize without the snapshot: %v", err)
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// A restore stops at the first error, and a load cut short starts over
// from an empty volume.
func TestRestoreRetry(t *testing.T) {
	ctx, st, docker, r, restore := testDB(t)
	file := filepath.Join(t.TempDir(), "dump.sql")
	os.WriteFile(file, []byte("CREATE TABLE x;"), 0o644)
	*restore = Restore{ID: "nightly", File: file}
	fail := true
	docker.ExecFunc = func(_ string, cmd []string) (int, string) {
		if cmd[0] == "sh" && strings.Contains(cmd[2], "psql") {
			if !strings.Contains(cmd[2], "ON_ERROR_STOP=1") || !strings.Contains(cmd[2], `'CREATE ROLE admin;'`) {
				t.Errorf("restore command %q", cmd[2])
			}
			if fail {
				return 3, "ERROR: relation \"x\" already exists"
			}
		}
		return 0, ""
	}
	db, _ := st.Create(model.KindDBInstance, "copy", "", model.DBInstanceSpec{}, nil)
	if _, err := r.Reconcile(ctx, db); err == nil {
		t.Fatal("failed restore not reported")
	}
	db, _ = st.Get(db.Kind, db.ID)
	var status model.DBStatus
	db.DecodeStatus(&status)
	if status.RestoreStarted != "nightly" || status.Restored != "" {
		t.Fatalf("status after a failed load: %+v", status)
	}
	rec := &volumeRecorder{FakeDocker: docker}
	r.Docker = rec
	fail = false
	out, err := r.Reconcile(ctx, db)
	if err != nil || out.Status.(model.DBStatus).Restored != "nightly" || out.Status.(model.DBStatus).RestoreStarted != "" {
		t.Fatalf("retry: %+v, %v", out, err)
	}
	if len(rec.removed) != 1 || rec.removed[0] != "t-rds-copy-data" {
		t.Errorf("volumes removed: %v", rec.removed)
	}
}

// A dump sets the master password back to the one it was taken with: the
// database gets its own again, and a second load changes nothing.
func TestRestoreKeepsTheNewPassword(t *testing.T) {
	ctx, st, docker, r, _ := testDB(t)
	file := filepath.Join(t.TempDir(), "dump")
	os.WriteFile(file, []byte("x"), 0o600)
	held := "new-password"
	docker.ExecFunc = func(_ string, cmd []string) (int, string) {
		script := cmd[len(cmd)-1]
		switch {
		case strings.Contains(script, "mongorestore"):
			if !strings.Contains(script, "--port 27018") {
				t.Errorf("restore on another port: %s", script)
			}
			held = "source-password"
		case strings.Contains(script, "changeUserPassword"):
			if cmd[slices.Index(cmd, "-p")+1] != held {
				return 1, "Authentication failed."
			}
			held = "new-password"
		}
		return 0, "1"
	}
	r.Desired = func(*store.Object) (Desired, error) {
		e, err := MongoDB("5.0.0", "horde", "new-password", 27018, 0)
		return Desired{VPCID: "vpc-1", Service: "docdb", Engine: e, Password: "new-password", Backup: MongoBackup("horde", "new-password", 27018),
			Restore: &Restore{ID: "nightly", File: file, Password: "source-password"}}, err
	}
	db, _ := st.Create(model.KindDBCluster, "copy", "", model.DBClusterSpec{}, nil)
	out, err := r.Reconcile(ctx, db)
	if err != nil || out.Status.(model.DBStatus).Restored != "nightly" || held != "new-password" {
		t.Errorf("restored %+v, %v; the database holds %s", out, err, held)
	}
}

// A database that cannot run (a bad tag, a class set by hand) can still be
// deleted.
func TestFinalizeWithoutARunnableSpec(t *testing.T) {
	ctx, st, docker, r, _ := testDB(t)
	db, _ := st.Create(model.KindDBInstance, "game-db", "", model.DBInstanceSpec{}, nil)
	if _, err := r.Reconcile(ctx, db); err != nil {
		t.Fatal(err)
	}
	r.Desired = func(*store.Object) (Desired, error) {
		return Desired{Service: "rds"}, errors.New("unknown instance class")
	}
	if err := r.Finalize(ctx, db); err != nil || docker.Containers["t-rds-game-db"] != nil {
		t.Errorf("finalize: %v, container %+v", err, docker.Containers["t-rds-game-db"])
	}
}

type volumeRecorder struct {
	*runtime.FakeDocker
	removed []string
}

func (d *volumeRecorder) RemoveVolume(ctx context.Context, name string) error {
	d.removed = append(d.removed, name)
	return d.FakeDocker.RemoveVolume(ctx, name)
}
