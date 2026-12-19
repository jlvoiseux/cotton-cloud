package databases

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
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
	backup := PostgresBackup("admin", "pw")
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
