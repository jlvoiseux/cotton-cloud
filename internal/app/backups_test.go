package app

import (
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
