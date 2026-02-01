package mappers

import (
	"testing"
)

func TestDynamoDBTableLifecycle(t *testing.T) {
	m := NewDynamoDBMapper()
	store := newTestStore()
	id := testIdentity()

	// Create table
	result, err := m.Handle("CreateTable", map[string]any{
		"TableName":   "my-table",
		"BillingMode": "PAY_PER_REQUEST",
		"KeySchema": []any{
			map[string]any{"AttributeName": "pk", "KeyType": "HASH"},
			map[string]any{"AttributeName": "sk", "KeyType": "RANGE"},
		},
		"AttributeDefinitions": []any{
			map[string]any{"AttributeName": "pk", "AttributeType": "S"},
			map[string]any{"AttributeName": "sk", "AttributeType": "S"},
		},
	}, store, id)
	if err != nil {
		t.Fatalf("CreateTable error: %v", err)
	}
	td := result.(map[string]any)["TableDescription"].(map[string]any)
	if td["TableName"] != "my-table" {
		t.Errorf("TableName = %q", td["TableName"])
	}
	if td["TableStatus"] != "ACTIVE" {
		t.Errorf("TableStatus = %q", td["TableStatus"])
	}

	// Describe table
	descResult, err := m.Handle("DescribeTable", map[string]any{
		"TableName": "my-table",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeTable error: %v", err)
	}
	table := descResult.(map[string]any)["Table"].(map[string]any)
	if table["TableStatus"] != "ACTIVE" {
		t.Errorf("describe TableStatus = %q", table["TableStatus"])
	}
	ks := table["KeySchema"].([]any)
	if len(ks) != 2 {
		t.Errorf("expected 2 key schema entries, got %d", len(ks))
	}

	// DescribeTimeToLive
	ttlResult, err := m.Handle("DescribeTimeToLive", map[string]any{
		"TableName": "my-table",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeTimeToLive error: %v", err)
	}
	ttl := ttlResult.(map[string]any)["TimeToLiveDescription"].(map[string]any)
	if ttl["TimeToLiveStatus"] != "DISABLED" {
		t.Errorf("TTL status = %q", ttl["TimeToLiveStatus"])
	}

	// DescribeContinuousBackups
	backupsResult, err := m.Handle("DescribeContinuousBackups", map[string]any{
		"TableName": "my-table",
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeContinuousBackups error: %v", err)
	}
	backups := backupsResult.(map[string]any)["ContinuousBackupsDescription"].(map[string]any)
	if backups["ContinuousBackupsStatus"] != "ENABLED" {
		t.Errorf("ContinuousBackupsStatus = %q", backups["ContinuousBackupsStatus"])
	}
	pitr := backups["PointInTimeRecoveryDescription"].(map[string]any)
	if pitr["PointInTimeRecoveryStatus"] != "DISABLED" {
		t.Errorf("PITR status = %q", pitr["PointInTimeRecoveryStatus"])
	}

	// Delete table
	_, err = m.Handle("DeleteTable", map[string]any{
		"TableName": "my-table",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteTable error: %v", err)
	}
}

func TestDynamoDBTagging(t *testing.T) {
	m := NewDynamoDBMapper()
	store := newTestStore()
	id := testIdentity()

	// Create table
	result, _ := m.Handle("CreateTable", map[string]any{
		"TableName": "tag-table",
		"KeySchema": []any{
			map[string]any{"AttributeName": "id", "KeyType": "HASH"},
		},
		"AttributeDefinitions": []any{
			map[string]any{"AttributeName": "id", "AttributeType": "S"},
		},
	}, store, id)
	td := result.(map[string]any)["TableDescription"].(map[string]any)
	arn := td["TableArn"].(string)

	// Tag
	_, err := m.Handle("TagResource", map[string]any{
		"ResourceArn": arn,
		"Tags":        []any{map[string]any{"Key": "env", "Value": "test"}},
	}, store, id)
	if err != nil {
		t.Fatalf("TagResource error: %v", err)
	}

	// List tags
	tagResult, err := m.Handle("ListTagsOfResource", map[string]any{
		"ResourceArn": arn,
	}, store, id)
	if err != nil {
		t.Fatalf("ListTagsOfResource error: %v", err)
	}
	tags := tagResult.(map[string]any)["Tags"].([]map[string]string)
	if len(tags) != 1 {
		t.Fatalf("expected 1 tag, got %d", len(tags))
	}
}
