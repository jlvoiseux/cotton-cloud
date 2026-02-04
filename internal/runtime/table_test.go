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
