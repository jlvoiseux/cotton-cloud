package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type StorageRuntime struct {
	mu      sync.RWMutex
	objects map[string]map[string]*storedObject // bucket -> key -> object
	dataDir string                               // empty = in-memory only
}

type storedObject struct {
	Body     []byte
	Metadata map[string]string
}

func NewStorageRuntime(dataDir string) *StorageRuntime {
	return &StorageRuntime{
		objects: make(map[string]map[string]*storedObject),
		dataDir: dataDir,
	}
}

func (sr *StorageRuntime) CreateBucket(bucket string) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	if _, ok := sr.objects[bucket]; !ok {
		sr.objects[bucket] = make(map[string]*storedObject)
	}
	if sr.dataDir != "" {
		os.MkdirAll(filepath.Join(sr.dataDir, "s3", bucket), 0755)
	}
}

func (sr *StorageRuntime) DeleteBucket(bucket string) {
	sr.mu.Lock()
	defer sr.mu.Unlock()
	delete(sr.objects, bucket)
	if sr.dataDir != "" {
		os.RemoveAll(filepath.Join(sr.dataDir, "s3", bucket))
	}
}

func (sr *StorageRuntime) PutObject(bucket, key string, body []byte, metadata map[string]string) error {
	sr.mu.Lock()
	defer sr.mu.Unlock()

	bkt, ok := sr.objects[bucket]
	if !ok {
		bkt = make(map[string]*storedObject)
		sr.objects[bucket] = bkt
	}

	bkt[key] = &storedObject{Body: body, Metadata: metadata}

	if sr.dataDir != "" {
		return sr.writeToFS(bucket, key, body, metadata)
	}
	return nil
}

func (sr *StorageRuntime) GetObject(bucket, key string) ([]byte, map[string]string, error) {
	sr.mu.RLock()
	defer sr.mu.RUnlock()

	bkt, ok := sr.objects[bucket]
	if !ok {
		return nil, nil, fmt.Errorf("no such bucket: %s", bucket)
	}
	obj, ok := bkt[key]
	if !ok {
		return nil, nil, fmt.Errorf("no such key: %s/%s", bucket, key)
	}
	return obj.Body, obj.Metadata, nil
}

func (sr *StorageRuntime) HeadObject(bucket, key string) (map[string]string, error) {
	sr.mu.RLock()
	defer sr.mu.RUnlock()

	bkt, ok := sr.objects[bucket]
	if !ok {
		return nil, fmt.Errorf("no such bucket: %s", bucket)
	}
	obj, ok := bkt[key]
	if !ok {
		return nil, fmt.Errorf("no such key: %s/%s", bucket, key)
	}
	meta := make(map[string]string)
	for k, v := range obj.Metadata {
		meta[k] = v
	}
	meta["Content-Length"] = fmt.Sprintf("%d", len(obj.Body))
	return meta, nil
}

func (sr *StorageRuntime) DeleteObject(bucket, key string) error {
	sr.mu.Lock()
	defer sr.mu.Unlock()

	bkt, ok := sr.objects[bucket]
	if !ok {
		return nil
	}
	delete(bkt, key)

	if sr.dataDir != "" {
		p := filepath.Join(sr.dataDir, "s3", bucket, key)
		os.Remove(p)
		os.Remove(p + ".meta.json")
	}
	return nil
}

func (sr *StorageRuntime) ListObjectsV2(bucket, prefix, delimiter string) (keys []string, prefixes []string) {
	sr.mu.RLock()
	defer sr.mu.RUnlock()

	bkt, ok := sr.objects[bucket]
	if !ok {
		return nil, nil
	}

	prefixSet := make(map[string]bool)
	for k := range bkt {
		if prefix != "" && !strings.HasPrefix(k, prefix) {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(k, prefix)
			idx := strings.Index(rest, delimiter)
			if idx >= 0 {
				pfx := prefix + rest[:idx+len(delimiter)]
				prefixSet[pfx] = true
				continue
			}
		}
		keys = append(keys, k)
	}

	sort.Strings(keys)
	for p := range prefixSet {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)
	return keys, prefixes
}

func (sr *StorageRuntime) writeToFS(bucket, key string, body []byte, metadata map[string]string) error {
	dir := filepath.Join(sr.dataDir, "s3", bucket, filepath.Dir(key))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	p := filepath.Join(sr.dataDir, "s3", bucket, key)
	if err := os.WriteFile(p, body, 0644); err != nil {
		return err
	}

	if metadata != nil && len(metadata) > 0 {
		metaBytes, err := json.Marshal(metadata)
		if err != nil {
			return err
		}
		if err := os.WriteFile(p+".meta.json", metaBytes, 0644); err != nil {
			return err
		}
	}
	return nil
}
