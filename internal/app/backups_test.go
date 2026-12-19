package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func TestAutomatedSnapshots(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	db, _ := st.Create(model.KindDBInstance, "game-db", "", model.DBInstanceSpec{Engine: "postgres", BackupRetention: 2}, nil)
	st.UpdateStatus(db.Kind, db.ID, store.StatusUpdate{Phase: store.PhaseActive})
	none, _ := st.Create(model.KindDBInstance, "scratch", "", model.DBInstanceSpec{Engine: "postgres", BackupRetention: 0}, nil)
	st.UpdateStatus(none.Kind, none.ID, store.StatusUpdate{Phase: store.PhaseActive})

	day0 := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)
	count := func() (live, deleting int) {
		snaps, _ := st.List(model.KindDBSnapshot)
		for _, s := range snaps {
			if s.Deleting {
				deleting++
			} else {
				live++
			}
		}
		return
	}
	AutomatedSnapshots(st, id, day0)
	AutomatedSnapshots(st, id, day0.Add(time.Hour)) // not a day yet
	if live, _ := count(); live != 1 {
		t.Fatalf("%d snapshots after day 0", live)
	}
	if _, err := st.Get(model.KindDBSnapshot, "rds:game-db-2026-03-01-03-00"); err != nil {
		t.Error(err)
	}
	for d := 1; d <= 3; d++ {
		AutomatedSnapshots(st, id, day0.Add(time.Duration(d)*24*time.Hour+time.Minute))
	}
	if live, deleting := count(); live != 3 || deleting != 1 { // the day-1 snapshot is exactly 2 days old
		t.Errorf("live %d, deleting %d; want what is at most 2 days old kept", live, deleting)
	}
}

func TestSnapshotImportRefusesPaths(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	a := &App{Store: st, Config: Config{DataDir: t.TempDir()}}
	srv := httptest.NewServer(a.snapshotsHandler())
	defer srv.Close()
	for _, path := range []string{
		"/_cotton/snapshots/rds-snapshot/..%2F..%2Fevil",
		"/_cotton/snapshots/..%2F..%2Fevil/snap",
		"/_cotton/snapshots/rds-snapshot/rds:automated",
	} {
		req, _ := http.NewRequest(http.MethodPut, srv.URL+path, strings.NewReader("dump"))
		req.Header.Set("X-Cotton-Snapshot", `{"engine":"postgres"}`)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %s: %d", path, resp.StatusCode)
		}
	}
	if entries, _ := os.ReadDir(a.Config.DataDir); len(entries) > 0 {
		t.Errorf("files written: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(a.Config.DataDir, "..", "evil.dump")); err == nil {
		t.Error("wrote outside the data dir")
	}
}
