package resources

import "testing"

func TestBucket(t *testing.T) {
	s := newTestStore()
	b, err := s.Create("bucket", "my-bucket", map[string]any{
		"Name": "my-bucket",
	})
	if err != nil {
		t.Fatalf("Create bucket: %v", err)
	}
	if b.Spec["ACL"] != "private" {
		t.Errorf("ACL = %v, want private", b.Spec["ACL"])
	}
}

func TestTableWithHashAndRange(t *testing.T) {
	s := newTestStore()
	tbl, err := s.Create("table", "my-table", map[string]any{
		"Name":     "my-table",
		"HashKey":  "pk",
		"RangeKey": "sk",
		"Attributes": []map[string]any{
			{"AttributeName": "pk", "AttributeType": "S"},
			{"AttributeName": "sk", "AttributeType": "S"},
		},
	})
	if err != nil {
		t.Fatalf("Create table: %v", err)
	}
	if tbl.Status["TableStatus"] != "ACTIVE" {
		t.Errorf("TableStatus = %v, want ACTIVE", tbl.Status["TableStatus"])
	}

	keySchema, ok := tbl.Outputs["KeySchema"].([]map[string]any)
	if !ok {
		t.Fatal("KeySchema should be []map[string]any")
	}
	if len(keySchema) != 2 {
		t.Fatalf("KeySchema len = %d, want 2", len(keySchema))
	}
	if keySchema[0]["AttributeName"] != "pk" || keySchema[0]["KeyType"] != "HASH" {
		t.Errorf("first key element wrong: %v", keySchema[0])
	}
	if keySchema[1]["AttributeName"] != "sk" || keySchema[1]["KeyType"] != "RANGE" {
		t.Errorf("second key element wrong: %v", keySchema[1])
	}
}

func TestTableHashOnly(t *testing.T) {
	s := newTestStore()
	tbl, err := s.Create("table", "simple", map[string]any{
		"Name":    "simple",
		"HashKey": "id",
	})
	if err != nil {
		t.Fatalf("Create table: %v", err)
	}
	keySchema := tbl.Outputs["KeySchema"].([]map[string]any)
	if len(keySchema) != 1 {
		t.Errorf("KeySchema len = %d, want 1", len(keySchema))
	}
	if tbl.Outputs["ItemCount"] != 0 {
		t.Errorf("ItemCount = %v, want 0", tbl.Outputs["ItemCount"])
	}
}
