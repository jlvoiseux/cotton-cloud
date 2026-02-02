package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestInMemoryPutGet(t *testing.T) {
	sr := NewStorageRuntime("")

	sr.CreateBucket("test-bucket")
	err := sr.PutObject("test-bucket", "key1", []byte("hello world"), map[string]string{"Content-Type": "text/plain"})
	if err != nil {
		t.Fatal(err)
	}

	body, meta, err := sr.GetObject("test-bucket", "key1")
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello world" {
		t.Fatalf("expected 'hello world', got %q", string(body))
	}
	if meta["Content-Type"] != "text/plain" {
		t.Fatalf("expected Content-Type text/plain, got %q", meta["Content-Type"])
	}
}

func TestInMemoryDeleteObject(t *testing.T) {
	sr := NewStorageRuntime("")
	sr.CreateBucket("test-bucket")
	sr.PutObject("test-bucket", "key1", []byte("data"), nil)

	sr.DeleteObject("test-bucket", "key1")

	_, _, err := sr.GetObject("test-bucket", "key1")
	if err == nil {
		t.Fatal("expected error after delete")
	}
}

func TestInMemoryHeadObject(t *testing.T) {
	sr := NewStorageRuntime("")
	sr.CreateBucket("test-bucket")
	sr.PutObject("test-bucket", "key1", []byte("12345"), map[string]string{"x-custom": "val"})

	meta, err := sr.HeadObject("test-bucket", "key1")
	if err != nil {
		t.Fatal(err)
	}
	if meta["Content-Length"] != "5" {
		t.Fatalf("expected Content-Length 5, got %q", meta["Content-Length"])
	}
	if meta["x-custom"] != "val" {
		t.Fatalf("expected x-custom val, got %q", meta["x-custom"])
	}
}

func TestInMemoryListWithPrefix(t *testing.T) {
	sr := NewStorageRuntime("")
	sr.CreateBucket("test-bucket")
	sr.PutObject("test-bucket", "dir/a.txt", []byte("a"), nil)
	sr.PutObject("test-bucket", "dir/b.txt", []byte("b"), nil)
	sr.PutObject("test-bucket", "other.txt", []byte("c"), nil)

	keys, _ := sr.ListObjectsV2("test-bucket", "dir/", "")
	if len(keys) != 2 {
		t.Fatalf("expected 2 keys with prefix dir/, got %d: %v", len(keys), keys)
	}
}

func TestInMemoryListWithDelimiter(t *testing.T) {
	sr := NewStorageRuntime("")
	sr.CreateBucket("test-bucket")
	sr.PutObject("test-bucket", "photos/2023/a.jpg", []byte("a"), nil)
	sr.PutObject("test-bucket", "photos/2024/b.jpg", []byte("b"), nil)
	sr.PutObject("test-bucket", "photos/c.jpg", []byte("c"), nil)

	keys, prefixes := sr.ListObjectsV2("test-bucket", "photos/", "/")
	if len(keys) != 1 {
		t.Fatalf("expected 1 key, got %d: %v", len(keys), keys)
	}
	if keys[0] != "photos/c.jpg" {
		t.Fatalf("expected photos/c.jpg, got %s", keys[0])
	}
	if len(prefixes) != 2 {
		t.Fatalf("expected 2 common prefixes, got %d: %v", len(prefixes), prefixes)
	}
}

func TestFilesystemPutGet(t *testing.T) {
	dir := t.TempDir()
	sr := NewStorageRuntime(dir)

	sr.CreateBucket("fs-bucket")
	sr.PutObject("fs-bucket", "test.txt", []byte("filesystem test"), map[string]string{"Author": "test"})

	// Verify file on disk
	data, err := os.ReadFile(filepath.Join(dir, "s3", "fs-bucket", "test.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "filesystem test" {
		t.Fatalf("expected 'filesystem test', got %q", string(data))
	}

	// Verify metadata sidecar
	metaData, err := os.ReadFile(filepath.Join(dir, "s3", "fs-bucket", "test.txt.meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	var meta map[string]string
	json.Unmarshal(metaData, &meta)
	if meta["Author"] != "test" {
		t.Fatalf("expected Author=test, got %q", meta["Author"])
	}

	// Verify in-memory read still works
	body, readMeta, err := sr.GetObject("fs-bucket", "test.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "filesystem test" {
		t.Fatalf("expected 'filesystem test', got %q", string(body))
	}
	if readMeta["Author"] != "test" {
		t.Fatalf("expected Author=test in metadata")
	}
}

func TestFilesystemDelete(t *testing.T) {
	dir := t.TempDir()
	sr := NewStorageRuntime(dir)

	sr.CreateBucket("fs-bucket")
	sr.PutObject("fs-bucket", "del.txt", []byte("data"), map[string]string{"k": "v"})

	sr.DeleteObject("fs-bucket", "del.txt")

	// File should be gone
	_, err := os.Stat(filepath.Join(dir, "s3", "fs-bucket", "del.txt"))
	if !os.IsNotExist(err) {
		t.Fatal("file still exists after delete")
	}
	_, err = os.Stat(filepath.Join(dir, "s3", "fs-bucket", "del.txt.meta.json"))
	if !os.IsNotExist(err) {
		t.Fatal("meta file still exists after delete")
	}
}

func TestDeleteBucketCleansUp(t *testing.T) {
	sr := NewStorageRuntime("")
	sr.CreateBucket("del-bucket")
	sr.PutObject("del-bucket", "key1", []byte("data"), nil)
	sr.DeleteBucket("del-bucket")

	_, _, err := sr.GetObject("del-bucket", "key1")
	if err == nil {
		t.Fatal("expected error after bucket delete")
	}
}

func TestGetObjectMissingBucket(t *testing.T) {
	sr := NewStorageRuntime("")
	_, _, err := sr.GetObject("nonexistent", "key")
	if err == nil {
		t.Fatal("expected error for missing bucket")
	}
}

func TestGetObjectMissingKey(t *testing.T) {
	sr := NewStorageRuntime("")
	sr.CreateBucket("test-bucket")
	_, _, err := sr.GetObject("test-bucket", "missing")
	if err == nil {
		t.Fatal("expected error for missing key")
	}
}
