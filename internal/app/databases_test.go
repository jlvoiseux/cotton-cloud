package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// A seed tag can come from any container on the Mac: only files in the
// seed directory are loaded.
func TestSeedFile(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write := func(path string) {
		if err := os.WriteFile(path, []byte("SELECT 1;"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "fixture.sql"))
	write(filepath.Join(outside, "secret"))
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "sub", "nested.sql"))
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "link.sql")); err != nil {
		t.Fatal(err)
	}

	for _, seed := range []string{filepath.Join(dir, "fixture.sql"), "fixture.sql", "sub/nested.sql"} {
		if _, err := seedFile(dir, seed); err != nil {
			t.Errorf("%s refused: %v", seed, err)
		}
	}
	for _, seed := range []string{
		filepath.Join(outside, "secret"),
		"../" + filepath.Base(outside) + "/secret",
		filepath.Join(dir, "..", filepath.Base(outside), "secret"),
		"link.sql",
		"sub",
		"missing.sql",
	} {
		if f, err := seedFile(dir, seed); err == nil {
			t.Errorf("%s accepted as %s", seed, f)
		}
	}
	if _, err := seedFile(filepath.Join(dir, "absent"), "fixture.sql"); err == nil {
		t.Error("missing seed directory accepted")
	}
}

// A seed that can never load says so instead of waiting.
func TestRestoreSource(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	a := &App{Store: st}
	if r := a.restoreSource(model.KindDBSnapshot, "", ""); r != nil {
		t.Errorf("no seed: %+v", r)
	}
	if r := a.restoreSource(model.KindDBSnapshot, "", "snapshot:gone"); r.Err == nil {
		t.Error("a missing snapshot is waited for")
	}
	st.Create(model.KindDBSnapshot, "nightly", "", model.DBSnapshotSpec{MasterPassword: "pw"}, nil)
	if r := a.restoreSource(model.KindDBSnapshot, "", "snapshot:nightly"); r.Err != nil || r.File != "" {
		t.Errorf("a snapshot being taken: %+v", r)
	}
	st.UpdateStatus(model.KindDBSnapshot, "nightly", store.StatusUpdate{Phase: store.PhaseActive, Status: model.DBSnapshotStatus{File: "/x.sql"}})
	if r := a.restoreSource(model.KindDBSnapshot, "nightly", "fixture.sql"); r.File != "/x.sql" || r.Password != "pw" {
		t.Errorf("a taken snapshot: %+v", r)
	}
	st.UpdateStatus(model.KindDBSnapshot, "nightly", store.StatusUpdate{Phase: store.PhaseFailed, Message: "no space"})
	if r := a.restoreSource(model.KindDBSnapshot, "nightly", ""); r.Err == nil {
		t.Error("a failed snapshot is waited for")
	}
}
