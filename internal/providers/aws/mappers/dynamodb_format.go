package mappers

import (
	"fmt"
	"strings"
	"sync"
)

// MarshalDynamoDBValue converts a Go value to DynamoDB attribute value format.
func MarshalDynamoDBValue(val any) map[string]any {
	switch v := val.(type) {
	case string:
		return map[string]any{"S": v}
	case float64:
		return map[string]any{"N": strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", v), "0"), ".")}
	case int:
		return map[string]any{"N": fmt.Sprintf("%d", v)}
	case int64:
		return map[string]any{"N": fmt.Sprintf("%d", v)}
	case bool:
		return map[string]any{"BOOL": v}
	case map[string]any:
		m := make(map[string]any)
		for mk, mv := range v {
			m[mk] = MarshalDynamoDBValue(mv)
		}
		return map[string]any{"M": m}
	case []any:
		var list []any
		for _, lv := range v {
			list = append(list, MarshalDynamoDBValue(lv))
		}
		return map[string]any{"L": list}
	case nil:
		return map[string]any{"NULL": true}
	default:
		return map[string]any{"S": fmt.Sprintf("%v", v)}
	}
}

// UnmarshalDynamoDBValue converts a DynamoDB attribute value to a Go value.
func UnmarshalDynamoDBValue(av map[string]any) any {
	if s, ok := av["S"]; ok {
		return s
	}
	if n, ok := av["N"]; ok {
		if ns, ok := n.(string); ok {
			// Try int first, then float
			if strings.Contains(ns, ".") {
				var f float64
				fmt.Sscanf(ns, "%f", &f)
				return f
			}
			var i int64
			fmt.Sscanf(ns, "%d", &i)
			return float64(i) // JSON numbers are float64
		}
		return n
	}
	if b, ok := av["BOOL"]; ok {
		return b
	}
	if m, ok := av["M"]; ok {
		if mm, ok := m.(map[string]any); ok {
			result := make(map[string]any)
			for k, v := range mm {
				if vm, ok := v.(map[string]any); ok {
					result[k] = UnmarshalDynamoDBValue(vm)
				}
			}
			return result
		}
	}
	if l, ok := av["L"]; ok {
		if ll, ok := l.([]any); ok {
			var result []any
			for _, v := range ll {
				if vm, ok := v.(map[string]any); ok {
					result = append(result, UnmarshalDynamoDBValue(vm))
				}
			}
			return result
		}
	}
	if _, ok := av["NULL"]; ok {
		return nil
	}
	return nil
}

// MarshalDynamoDBItem converts a Go map to DynamoDB item format.
func MarshalDynamoDBItem(item map[string]any) map[string]any {
	result := make(map[string]any)
	for k, v := range item {
		result[k] = MarshalDynamoDBValue(v)
	}
	return result
}

// UnmarshalDynamoDBItem converts a DynamoDB item to a Go map.
func UnmarshalDynamoDBItem(ddbItem map[string]any) map[string]any {
	result := make(map[string]any)
	for k, v := range ddbItem {
		if vm, ok := v.(map[string]any); ok {
			result[k] = UnmarshalDynamoDBValue(vm)
		}
	}
	return result
}

// extractDDBKeyValue extracts the actual value from a DynamoDB attribute value.
func extractDDBKeyValue(av map[string]any) any {
	if s, ok := av["S"]; ok {
		return s
	}
	if n, ok := av["N"]; ok {
		return n // Keep as string for consistent comparison
	}
	if b, ok := av["BOOL"]; ok {
		return b
	}
	if _, ok := av["NULL"]; ok {
		return nil
	}
	return nil
}

// makePrimaryKeyDDB creates a primary key string from a DynamoDB-format item.
func makePrimaryKeyDDB(item map[string]any, hashKey, rangeKey string) string {
	hashVal := ""
	if av, ok := item[hashKey].(map[string]any); ok {
		hashVal = fmt.Sprintf("%v", extractDDBKeyValue(av))
	}
	pk := hashVal
	if rangeKey != "" {
		rangeVal := ""
		if av, ok := item[rangeKey].(map[string]any); ok {
			rangeVal = fmt.Sprintf("%v", extractDDBKeyValue(av))
		}
		pk += "|" + rangeVal
	}
	return pk
}

// DynamoDBItemCache caches DynamoDB items in their original wire format.
// This preserves exact formatting (e.g., "42.50" stays as "42.50", not "42.5")
// which is important for Terraform state verification.
type DynamoDBItemCache struct {
	mu    sync.RWMutex
	items map[string]map[string]map[string]any // tableName -> primaryKey -> raw DynamoDB item
}

// NewDynamoDBItemCache creates a new DynamoDB item cache.
func NewDynamoDBItemCache() *DynamoDBItemCache {
	return &DynamoDBItemCache{
		items: make(map[string]map[string]map[string]any),
	}
}

// Put stores a raw DynamoDB item in the cache.
func (c *DynamoDBItemCache) Put(tableName, primaryKey string, item map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.items[tableName] == nil {
		c.items[tableName] = make(map[string]map[string]any)
	}
	c.items[tableName][primaryKey] = item
}

// Get retrieves a raw DynamoDB item from the cache.
func (c *DynamoDBItemCache) Get(tableName, primaryKey string) (map[string]any, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if table, ok := c.items[tableName]; ok {
		if item, ok := table[primaryKey]; ok {
			return item, true
		}
	}
	return nil, false
}

// Delete removes an item from the cache.
func (c *DynamoDBItemCache) Delete(tableName, primaryKey string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if table, ok := c.items[tableName]; ok {
		delete(table, primaryKey)
	}
}

// DeleteTable removes all cached items for a table.
func (c *DynamoDBItemCache) DeleteTable(tableName string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.items, tableName)
}

// EnsureTable ensures the table exists in the cache.
func (c *DynamoDBItemCache) EnsureTable(tableName string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.items[tableName] == nil {
		c.items[tableName] = make(map[string]map[string]any)
	}
}
