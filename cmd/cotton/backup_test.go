package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPruneRemovesObjectsDeletedSince(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bucket")
	kept, stale := filepath.Join(dir, "a", "kept"), filepath.Join(dir, "a", "stale")
	if err := os.MkdirAll(filepath.Dir(kept), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{kept, stale} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := prune(dir, map[string]bool{kept: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Error("removed an object still in the bucket")
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("kept an object deleted since")
	}
	if err := prune(filepath.Join(dir, "none"), nil); err != nil {
		t.Errorf("empty bucket: %v", err)
	}
}
