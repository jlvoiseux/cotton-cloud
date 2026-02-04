package mappers

import (
	"testing"
)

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

func TestDynamoDBItemCache(t *testing.T) {
	cache := NewDynamoDBItemCache()

	// Store in DynamoDB format
	ddbItem := map[string]any{
		"userId": map[string]any{"S": "u1"},
		"name":   map[string]any{"S": "Alice"},
		"score":  map[string]any{"N": "42.50"}, // Note: decimal with trailing zero
	}

	cache.EnsureTable("users")
	cache.Put("users", "u1", ddbItem)

	// Get should return exact format
	rawItem, ok := cache.Get("users", "u1")
	if !ok {
		t.Fatal("expected item in cache")
	}
	if rawItem == nil {
		t.Fatal("expected item")
	}

	// Verify exact format preserved
	scoreAttr := rawItem["score"].(map[string]any)
	if scoreAttr["N"] != "42.50" {
		t.Fatalf("expected '42.50', got %v", scoreAttr["N"])
	}

	// Test Delete
	cache.Delete("users", "u1")
	_, ok = cache.Get("users", "u1")
	if ok {
		t.Fatal("expected item to be deleted")
	}

	// Test DeleteTable
	cache.Put("users", "u2", ddbItem)
	cache.DeleteTable("users")
	_, ok = cache.Get("users", "u2")
	if ok {
		t.Fatal("expected table to be deleted")
	}
}

func TestMakePrimaryKeyDDB(t *testing.T) {
	// Test with hash key only
	item := map[string]any{
		"userId": map[string]any{"S": "u1"},
		"name":   map[string]any{"S": "Alice"},
	}
	pk := makePrimaryKeyDDB(item, "userId", "")
	if pk != "u1" {
		t.Fatalf("expected 'u1', got %v", pk)
	}

	// Test with hash and range key
	item2 := map[string]any{
		"customerId": map[string]any{"S": "c1"},
		"orderId":    map[string]any{"S": "o1"},
	}
	pk2 := makePrimaryKeyDDB(item2, "customerId", "orderId")
	if pk2 != "c1|o1" {
		t.Fatalf("expected 'c1|o1', got %v", pk2)
	}

	// Test with numeric key
	item3 := map[string]any{
		"id": map[string]any{"N": "123"},
	}
	pk3 := makePrimaryKeyDDB(item3, "id", "")
	if pk3 != "123" {
		t.Fatalf("expected '123', got %v", pk3)
	}
}

func TestExtractDDBKeyValue(t *testing.T) {
	tests := []struct {
		name     string
		av       map[string]any
		expected any
	}{
		{"string", map[string]any{"S": "hello"}, "hello"},
		{"number", map[string]any{"N": "42"}, "42"},
		{"bool", map[string]any{"BOOL": true}, true},
		{"null", map[string]any{"NULL": true}, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractDDBKeyValue(tt.av)
			if result != tt.expected {
				t.Fatalf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}
