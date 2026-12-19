package app

import (
	"os"
	"path/filepath"
	"testing"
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
