package runtime

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

type TableRuntime struct {
	mu      sync.RWMutex
	tables  map[string]*tableData
	seedDir string
}

type tableData struct {
	hashKey  string
	rangeKey string
	items    map[string]map[string]any // primaryKey -> item (native format)
}

func NewTableRuntime(seedDir string) *TableRuntime {
	return &TableRuntime{
		tables:  make(map[string]*tableData),
		seedDir: seedDir,
	}
}

func (tr *TableRuntime) CreateTable(name, hashKey, rangeKey string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	tr.tables[name] = &tableData{
		hashKey:  hashKey,
		rangeKey: rangeKey,
		items:    make(map[string]map[string]any),
	}

	// Load seed data if available
	if tr.seedDir != "" {
		seedFile := filepath.Join(tr.seedDir, name+".json")
		data, err := os.ReadFile(seedFile)
		if err == nil {
			var items []map[string]any
			if json.Unmarshal(data, &items) == nil {
				td := tr.tables[name]
				for _, item := range items {
					pk := makePrimaryKey(item, td.hashKey, td.rangeKey)
					td.items[pk] = item
				}
				slog.Info("loaded seed data", "table", name, "items", len(items))
			}
		}
	}
}

func (tr *TableRuntime) DeleteTable(name string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	delete(tr.tables, name)
}

// PutItem stores an item in native format.
func (tr *TableRuntime) PutItem(tableName string, item map[string]any) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	td, ok := tr.tables[tableName]
	if !ok {
		return fmt.Errorf("table not found: %s", tableName)
	}

	pk := makePrimaryKey(item, td.hashKey, td.rangeKey)
	td.items[pk] = item
	return nil
}

// GetItem retrieves an item in native format.
func (tr *TableRuntime) GetItem(tableName string, key map[string]any) (map[string]any, error) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()

	td, ok := tr.tables[tableName]
	if !ok {
		return nil, fmt.Errorf("table not found: %s", tableName)
	}

	pk := makePrimaryKey(key, td.hashKey, td.rangeKey)
	item, ok := td.items[pk]
	if !ok {
		return nil, nil // DynamoDB returns empty item, not error
	}
	return item, nil
}

// DeleteItem removes an item. Key should be in native format.
func (tr *TableRuntime) DeleteItem(tableName string, key map[string]any) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	td, ok := tr.tables[tableName]
	if !ok {
		return fmt.Errorf("table not found: %s", tableName)
	}

	pk := makePrimaryKey(key, td.hashKey, td.rangeKey)
	delete(td.items, pk)
	return nil
}

// Scan returns all items in native format.
func (tr *TableRuntime) Scan(tableName string) ([]map[string]any, error) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()

	td, ok := tr.tables[tableName]
	if !ok {
		return nil, fmt.Errorf("table not found: %s", tableName)
	}

	var items []map[string]any
	for _, item := range td.items {
		items = append(items, item)
	}
	return items, nil
}

// Query returns items matching the partition key in native format.
func (tr *TableRuntime) Query(tableName string, partitionKeyName string, partitionKeyValue any) ([]map[string]any, error) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()

	td, ok := tr.tables[tableName]
	if !ok {
		return nil, fmt.Errorf("table not found: %s", tableName)
	}

	var items []map[string]any
	for _, item := range td.items {
		if v, ok := item[partitionKeyName]; ok && fmt.Sprintf("%v", v) == fmt.Sprintf("%v", partitionKeyValue) {
			items = append(items, item)
		}
	}

	// Sort by range key if present
	if td.rangeKey != "" {
		sort.Slice(items, func(i, j int) bool {
			vi := fmt.Sprintf("%v", items[i][td.rangeKey])
			vj := fmt.Sprintf("%v", items[j][td.rangeKey])
			return vi < vj
		})
	}

	return items, nil
}

// UpdateItem updates an item. Key and updates should be in native format.
func (tr *TableRuntime) UpdateItem(tableName string, key map[string]any, updates map[string]any) (map[string]any, error) {
	tr.mu.Lock()
	defer tr.mu.Unlock()

	td, ok := tr.tables[tableName]
	if !ok {
		return nil, fmt.Errorf("table not found: %s", tableName)
	}

	pk := makePrimaryKey(key, td.hashKey, td.rangeKey)
	item, ok := td.items[pk]
	if !ok {
		// Create new item with key + updates
		item = make(map[string]any)
		for k, v := range key {
			item[k] = v
		}
	}

	for k, v := range updates {
		if v == nil {
			delete(item, k)
		} else {
			item[k] = v
		}
	}

	td.items[pk] = item
	return item, nil
}

func (tr *TableRuntime) BatchGetItem(requests map[string][]map[string]any) (map[string][]map[string]any, error) {
	results := make(map[string][]map[string]any)

	for tableName, keys := range requests {
		for _, key := range keys {
			item, err := tr.GetItem(tableName, key)
			if err != nil {
				return nil, err
			}
			if item != nil {
				results[tableName] = append(results[tableName], item)
			}
		}
	}

	return results, nil
}

func (tr *TableRuntime) BatchWriteItem(requests map[string][]batchWriteRequest) error {
	for tableName, ops := range requests {
		for _, op := range ops {
			if op.PutItem != nil {
				if err := tr.PutItem(tableName, op.PutItem); err != nil {
					return err
				}
			}
			if op.DeleteKey != nil {
				if err := tr.DeleteItem(tableName, op.DeleteKey); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type batchWriteRequest struct {
	PutItem   map[string]any
	DeleteKey map[string]any
}

func (tr *TableRuntime) ItemCount(tableName string) int {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	td, ok := tr.tables[tableName]
	if !ok {
		return 0
	}
	return len(td.items)
}

func (tr *TableRuntime) GetTableInfo(tableName string) (hashKey, rangeKey string, ok bool) {
	tr.mu.RLock()
	defer tr.mu.RUnlock()
	td, exists := tr.tables[tableName]
	if !exists {
		return "", "", false
	}
	return td.hashKey, td.rangeKey, true
}

// makePrimaryKey creates a primary key string from a native-format item.
func makePrimaryKey(item map[string]any, hashKey, rangeKey string) string {
	pk := fmt.Sprintf("%v", item[hashKey])
	if rangeKey != "" {
		pk += "|" + fmt.Sprintf("%v", item[rangeKey])
	}
	return pk
}
