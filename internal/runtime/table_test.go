package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPutItemGetItem(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("users", "userId", "")

	err := tr.PutItem("users", map[string]any{"userId": "u1", "name": "Alice"})
	if err != nil {
		t.Fatal(err)
	}

	item, err := tr.GetItem("users", map[string]any{"userId": "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if item["name"] != "Alice" {
		t.Fatalf("expected Alice, got %v", item["name"])
	}
}

func TestPutItemGetItemCompositeKey(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("orders", "customerId", "orderId")

	tr.PutItem("orders", map[string]any{"customerId": "c1", "orderId": "o1", "total": 100})
	tr.PutItem("orders", map[string]any{"customerId": "c1", "orderId": "o2", "total": 200})

	item, _ := tr.GetItem("orders", map[string]any{"customerId": "c1", "orderId": "o1"})
	if item["total"] != 100 {
		t.Fatalf("expected 100, got %v", item["total"])
	}

	item, _ = tr.GetItem("orders", map[string]any{"customerId": "c1", "orderId": "o2"})
	if item["total"] != 200 {
		t.Fatalf("expected 200, got %v", item["total"])
	}
}

func TestScan(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("items", "id", "")

	tr.PutItem("items", map[string]any{"id": "1", "val": "a"})
	tr.PutItem("items", map[string]any{"id": "2", "val": "b"})
	tr.PutItem("items", map[string]any{"id": "3", "val": "c"})

	items, err := tr.Scan("items")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
}

func TestDeleteItem(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("items", "id", "")

	tr.PutItem("items", map[string]any{"id": "1", "val": "a"})
	tr.DeleteItem("items", map[string]any{"id": "1"})

	item, _ := tr.GetItem("items", map[string]any{"id": "1"})
	if item != nil {
		t.Fatal("expected nil item after delete")
	}
}

func TestQueryByPartitionKey(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("orders", "customerId", "orderId")

	tr.PutItem("orders", map[string]any{"customerId": "c1", "orderId": "o1"})
	tr.PutItem("orders", map[string]any{"customerId": "c1", "orderId": "o2"})
	tr.PutItem("orders", map[string]any{"customerId": "c2", "orderId": "o3"})

	items, err := tr.Query("orders", "customerId", "c1")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items for c1, got %d", len(items))
	}
}

func TestUpdateItem(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("items", "id", "")

	tr.PutItem("items", map[string]any{"id": "1", "val": "old"})

	item, err := tr.UpdateItem("items", map[string]any{"id": "1"}, map[string]any{"val": "new", "extra": "added"})
	if err != nil {
		t.Fatal(err)
	}
	if item["val"] != "new" {
		t.Fatalf("expected 'new', got %v", item["val"])
	}
	if item["extra"] != "added" {
		t.Fatalf("expected 'added', got %v", item["extra"])
	}
}

func TestSeedLoading(t *testing.T) {
	dir := t.TempDir()

	seedData := []map[string]any{
		{"userId": "u1", "name": "Alice"},
		{"userId": "u2", "name": "Bob"},
	}
	data, _ := json.Marshal(seedData)
	os.WriteFile(filepath.Join(dir, "users.json"), data, 0644)

	tr := NewTableRuntime(dir)
	tr.CreateTable("users", "userId", "")

	items, _ := tr.Scan("users")
	if len(items) != 2 {
		t.Fatalf("expected 2 seeded items, got %d", len(items))
	}
}

func TestMarshalUnmarshalDynamoDB(t *testing.T) {
	tests := []struct {
		name string
		val  any
		ddb  map[string]any
	}{
		{"string", "hello", map[string]any{"S": "hello"}},
		{"number_int", float64(42), map[string]any{"N": "42"}},
		{"bool", true, map[string]any{"BOOL": true}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			marshaled := MarshalDynamoDBValue(tt.val)
			// Check the type key
			for k := range tt.ddb {
				if _, ok := marshaled[k]; !ok {
					t.Fatalf("expected key %s in marshaled value", k)
				}
			}

			unmarshaled := UnmarshalDynamoDBValue(tt.ddb)
			if tt.name == "number_int" {
				// Numbers come back as float64
				if unmarshaled != float64(42) {
					t.Fatalf("expected 42, got %v", unmarshaled)
				}
			} else {
				if unmarshaled != tt.val {
					t.Fatalf("unmarshal: expected %v, got %v", tt.val, unmarshaled)
				}
			}
		})
	}
}

func TestMarshalUnmarshalMap(t *testing.T) {
	val := map[string]any{"nested": "value"}
	marshaled := MarshalDynamoDBValue(val)
	if _, ok := marshaled["M"]; !ok {
		t.Fatal("expected M key")
	}
	m := marshaled["M"].(map[string]any)
	if nested, ok := m["nested"].(map[string]any); ok {
		if nested["S"] != "value" {
			t.Fatalf("expected S:value, got %v", nested)
		}
	} else {
		t.Fatal("expected nested map")
	}

	unmarshaled := UnmarshalDynamoDBValue(marshaled)
	um := unmarshaled.(map[string]any)
	if um["nested"] != "value" {
		t.Fatalf("expected value, got %v", um["nested"])
	}
}

func TestMarshalUnmarshalList(t *testing.T) {
	val := []any{"a", "b"}
	marshaled := MarshalDynamoDBValue(val)
	if _, ok := marshaled["L"]; !ok {
		t.Fatal("expected L key")
	}

	unmarshaled := UnmarshalDynamoDBValue(marshaled)
	list := unmarshaled.([]any)
	if len(list) != 2 {
		t.Fatalf("expected 2 items, got %d", len(list))
	}
	if list[0] != "a" || list[1] != "b" {
		t.Fatalf("expected [a, b], got %v", list)
	}
}

func TestMarshalUnmarshalItem(t *testing.T) {
	item := map[string]any{
		"id":    "u1",
		"name":  "Alice",
		"age":   float64(30),
		"admin": true,
	}

	ddbItem := MarshalDynamoDBItem(item)
	roundTripped := UnmarshalDynamoDBItem(ddbItem)

	if roundTripped["id"] != "u1" {
		t.Fatalf("id: expected u1, got %v", roundTripped["id"])
	}
	if roundTripped["name"] != "Alice" {
		t.Fatalf("name: expected Alice, got %v", roundTripped["name"])
	}
	if roundTripped["admin"] != true {
		t.Fatalf("admin: expected true, got %v", roundTripped["admin"])
	}
}

func TestDeleteTable(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("temp", "id", "")
	tr.PutItem("temp", map[string]any{"id": "1"})
	tr.DeleteTable("temp")

	_, err := tr.Scan("temp")
	if err == nil {
		t.Fatal("expected error after table delete")
	}
}

func TestBatchGetItem(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("items", "id", "")
	tr.PutItem("items", map[string]any{"id": "1", "val": "a"})
	tr.PutItem("items", map[string]any{"id": "2", "val": "b"})

	results, err := tr.BatchGetItem(map[string][]map[string]any{
		"items": {
			{"id": "1"},
			{"id": "2"},
			{"id": "3"}, // missing
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results["items"]) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results["items"]))
	}
}

// Test for Raw methods (DynamoDB format)
func TestPutItemRawGetItemRaw(t *testing.T) {
	tr := NewTableRuntime("")
	tr.CreateTable("users", "userId", "")

	// Store in DynamoDB format
	ddbItem := map[string]any{
		"userId": map[string]any{"S": "u1"},
		"name":   map[string]any{"S": "Alice"},
		"score":  map[string]any{"N": "42.50"}, // Note: decimal with trailing zero
	}
	err := tr.PutItemRaw("users", ddbItem)
	if err != nil {
		t.Fatal(err)
	}

	// Get raw should return exact format
	rawItem, err := tr.GetItemRaw("users", map[string]any{"userId": map[string]any{"S": "u1"}})
	if err != nil {
		t.Fatal(err)
	}
	if rawItem == nil {
		t.Fatal("expected item")
	}

	// Verify exact format preserved
	scoreAttr := rawItem["score"].(map[string]any)
	if scoreAttr["N"] != "42.50" {
		t.Fatalf("expected '42.50', got %v", scoreAttr["N"])
	}

	// Native get should also work
	nativeItem, _ := tr.GetItem("users", map[string]any{"userId": "u1"})
	if nativeItem["name"] != "Alice" {
		t.Fatalf("expected Alice, got %v", nativeItem["name"])
	}
}
