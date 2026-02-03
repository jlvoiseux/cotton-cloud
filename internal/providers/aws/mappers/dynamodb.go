package mappers

import (
	"fmt"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
)

type DynamoDBMapper struct{}

func NewDynamoDBMapper() *DynamoDBMapper {
	return &DynamoDBMapper{}
}

func (m *DynamoDBMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreateTable":
		return m.createTable(params, store, id)
	case "DescribeTable":
		return m.describeTable(params, store, id)
	case "DeleteTable":
		return m.deleteTable(params, store, id)
	case "DescribeTimeToLive":
		return m.describeTimeToLive(params, store)
	case "DescribeContinuousBackups":
		return m.describeContinuousBackups(params, store, id)
	case "ListTagsOfResource":
		return m.listTagsOfResource(params, store)
	case "TagResource":
		return m.tagResource(params, store)
	case "PutItem":
		return m.putItem(params, store)
	case "GetItem":
		return m.getItem(params, store)
	case "DeleteItem":
		return m.deleteItem(params, store)
	case "Scan":
		return m.scan(params, store)
	case "Query":
		return m.query(params, store)
	case "UpdateItem":
		return m.updateItem(params, store)
	case "BatchGetItem":
		return m.batchGetItem(params, store)
	case "BatchWriteItem":
		return m.batchWriteItem(params, store)
	default:
		return nil, fmt.Errorf("DynamoDB action not implemented: %s", action)
	}
}

func (m *DynamoDBMapper) createTable(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	tableName, _ := params["TableName"].(string)
	if tableName == "" {
		return nil, &core.InvalidParameterError{Field: "TableName", Message: "TableName is required"}
	}

	billingMode, _ := params["BillingMode"].(string)
	if billingMode == "" {
		billingMode = "PAY_PER_REQUEST"
	}

	keySchema, _ := params["KeySchema"].([]any)
	attrDefs, _ := params["AttributeDefinitions"].([]any)

	// Extract hash and range keys from KeySchema
	var hashKey, rangeKey string
	for _, ks := range keySchema {
		if m, ok := ks.(map[string]any); ok {
			keyType, _ := m["KeyType"].(string)
			attrName, _ := m["AttributeName"].(string)
			if keyType == "HASH" {
				hashKey = attrName
			} else if keyType == "RANGE" {
				rangeKey = attrName
			}
		}
	}

	// Convert attribute definitions to []map[string]any
	var attrs []map[string]any
	for _, ad := range attrDefs {
		if m, ok := ad.(map[string]any); ok {
			attrs = append(attrs, m)
		}
	}

	spec := map[string]any{
		"Name":        tableName,
		"BillingMode": billingMode,
		"HashKey":     hashKey,
	}
	if rangeKey != "" {
		spec["RangeKey"] = rangeKey
	}
	if len(attrs) > 0 {
		spec["Attributes"] = attrs
	}

	r, err := store.Create("table", tableName, spec)
	if err != nil {
		return nil, err
	}

	arn := id.DynamoDBARN(tableName)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", tableName)

	if tags, ok := params["Tags"].([]any); ok && len(tags) > 0 {
		store.SetTags(r.URN, awsutil.ParseECSTags(tags))
	}

	return map[string]any{
		"TableDescription": m.formatTableDescription(r, arn, keySchema, attrDefs),
	}, nil
}

func (m *DynamoDBMapper) describeTable(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	tableName, _ := params["TableName"].(string)
	r, err := store.GetByName("table", tableName)
	if err != nil {
		return nil, &core.NotFoundError{URN: tableName}
	}

	arn := r.ProviderARN["aws"]

	// Reconstruct KeySchema and AttributeDefinitions from outputs
	var keySchema []any
	if ks, ok := r.Outputs["KeySchema"].([]map[string]any); ok {
		for _, k := range ks {
			keySchema = append(keySchema, k)
		}
	}

	var attrDefs []any
	if attrs, ok := r.Spec["Attributes"].([]map[string]any); ok {
		for _, a := range attrs {
			attrDefs = append(attrDefs, a)
		}
	}

	return map[string]any{
		"Table": m.formatTableDescription(r, arn, keySchema, attrDefs),
	}, nil
}

func (m *DynamoDBMapper) deleteTable(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	tableName, _ := params["TableName"].(string)
	r, err := store.GetByName("table", tableName)
	if err != nil {
		return nil, &core.NotFoundError{URN: tableName}
	}

	arn := r.ProviderARN["aws"]

	var keySchema []any
	if ks, ok := r.Outputs["KeySchema"].([]map[string]any); ok {
		for _, k := range ks {
			keySchema = append(keySchema, k)
		}
	}

	var attrDefs []any
	if attrs, ok := r.Spec["Attributes"].([]map[string]any); ok {
		for _, a := range attrs {
			attrDefs = append(attrDefs, a)
		}
	}

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	r.Status["TableStatus"] = "DELETING"
	return map[string]any{
		"TableDescription": m.formatTableDescription(r, arn, keySchema, attrDefs),
	}, nil
}

func (m *DynamoDBMapper) describeTimeToLive(params map[string]any, store *core.Store) (any, error) {
	tableName, _ := params["TableName"].(string)
	_, err := store.GetByName("table", tableName)
	if err != nil {
		return nil, &core.NotFoundError{URN: tableName}
	}

	return map[string]any{
		"TimeToLiveDescription": map[string]any{
			"TimeToLiveStatus": "DISABLED",
		},
	}, nil
}

func (m *DynamoDBMapper) describeContinuousBackups(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	tableName, _ := params["TableName"].(string)
	_, err := store.GetByName("table", tableName)
	if err != nil {
		return nil, &core.NotFoundError{URN: tableName}
	}

	return map[string]any{
		"ContinuousBackupsDescription": map[string]any{
			"ContinuousBackupsStatus": "ENABLED",
			"PointInTimeRecoveryDescription": map[string]any{
				"PointInTimeRecoveryStatus": "DISABLED",
			},
		},
	}, nil
}

func (m *DynamoDBMapper) listTagsOfResource(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["ResourceArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, &core.NotFoundError{URN: arn}
	}

	tags, _ := store.GetTags(r.URN)
	var tagList []map[string]string
	for k, v := range tags {
		tagList = append(tagList, map[string]string{"Key": k, "Value": v})
	}

	return map[string]any{
		"Tags": tagList,
	}, nil
}

func (m *DynamoDBMapper) tagResource(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["ResourceArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, &core.NotFoundError{URN: arn}
	}

	if tags, ok := params["Tags"].([]any); ok {
		tagMap := make(map[string]string)
		for _, t := range tags {
			if m, ok := t.(map[string]any); ok {
				key, _ := m["Key"].(string)
				value, _ := m["Value"].(string)
				if key != "" {
					tagMap[key] = value
				}
			}
		}
		store.SetTags(r.URN, tagMap)
	}

	return map[string]any{}, nil
}

func (m *DynamoDBMapper) getTableRuntime(store *core.Store) *runtime.TableRuntime {
	if rt := store.Runtime(); rt != nil {
		if rm, ok := rt.(*runtime.RuntimeManager); ok {
			return rm.Tables
		}
	}
	return nil
}

func (m *DynamoDBMapper) putItem(params map[string]any, store *core.Store) (any, error) {
	tableName, _ := params["TableName"].(string)
	ddbItem, _ := params["Item"].(map[string]any)
	if ddbItem == nil {
		return nil, &core.InvalidParameterError{Field: "Item", Message: "Item is required"}
	}

	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{}, nil
	}

	// Use PutItemRaw to store both raw (for Terraform) and native (for app) versions
	if err := tr.PutItemRaw(tableName, ddbItem); err != nil {
		return nil, fmt.Errorf("PutItem: %w", err)
	}

	return map[string]any{}, nil
}

func (m *DynamoDBMapper) getItem(params map[string]any, store *core.Store) (any, error) {
	tableName, _ := params["TableName"].(string)
	ddbKey, _ := params["Key"].(map[string]any)
	if ddbKey == nil {
		return nil, &core.InvalidParameterError{Field: "Key", Message: "Key is required"}
	}

	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{}, nil
	}

	// Use GetItemRaw to return exact format for Terraform state verification
	item, err := tr.GetItemRaw(tableName, ddbKey)
	if err != nil {
		return nil, fmt.Errorf("GetItem: %w", err)
	}

	result := map[string]any{}
	if item != nil {
		result["Item"] = item
	}
	return result, nil
}

func (m *DynamoDBMapper) deleteItem(params map[string]any, store *core.Store) (any, error) {
	tableName, _ := params["TableName"].(string)
	ddbKey, _ := params["Key"].(map[string]any)
	if ddbKey == nil {
		return nil, &core.InvalidParameterError{Field: "Key", Message: "Key is required"}
	}

	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{}, nil
	}

	// Use DeleteItemRaw since key is in DynamoDB format
	if err := tr.DeleteItemRaw(tableName, ddbKey); err != nil {
		return nil, fmt.Errorf("DeleteItem: %w", err)
	}

	return map[string]any{}, nil
}

func (m *DynamoDBMapper) scan(params map[string]any, store *core.Store) (any, error) {
	tableName, _ := params["TableName"].(string)

	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{"Items": []any{}, "Count": 0, "ScannedCount": 0}, nil
	}

	// Scan returns native format items
	items, err := tr.Scan(tableName)
	if err != nil {
		return nil, fmt.Errorf("Scan: %w", err)
	}

	// Convert to DynamoDB format for API response
	var ddbItems []any
	for _, item := range items {
		ddbItems = append(ddbItems, runtime.MarshalDynamoDBItem(item))
	}
	if ddbItems == nil {
		ddbItems = []any{}
	}

	return map[string]any{
		"Items":        ddbItems,
		"Count":        len(ddbItems),
		"ScannedCount": len(ddbItems),
	}, nil
}

func (m *DynamoDBMapper) query(params map[string]any, store *core.Store) (any, error) {
	tableName, _ := params["TableName"].(string)

	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{"Items": []any{}, "Count": 0, "ScannedCount": 0}, nil
	}

	// Parse KeyConditionExpression to get partition key
	hashKey, _, ok := tr.GetTableInfo(tableName)
	if !ok {
		return nil, fmt.Errorf("table not found: %s", tableName)
	}

	var partitionValue any
	if exprValues, ok := params["ExpressionAttributeValues"].(map[string]any); ok {
		for _, v := range exprValues {
			if vm, ok := v.(map[string]any); ok {
				partitionValue = runtime.UnmarshalDynamoDBValue(vm)
				break
			}
		}
	}

	if partitionValue == nil {
		// Fallback: scan
		return m.scan(params, store)
	}

	// Query returns native format items
	items, err := tr.Query(tableName, hashKey, partitionValue)
	if err != nil {
		return nil, fmt.Errorf("Query: %w", err)
	}

	// Convert to DynamoDB format for API response
	var ddbItems []any
	for _, item := range items {
		ddbItems = append(ddbItems, runtime.MarshalDynamoDBItem(item))
	}
	if ddbItems == nil {
		ddbItems = []any{}
	}

	return map[string]any{
		"Items":        ddbItems,
		"Count":        len(ddbItems),
		"ScannedCount": len(ddbItems),
	}, nil
}

func (m *DynamoDBMapper) updateItem(params map[string]any, store *core.Store) (any, error) {
	tableName, _ := params["TableName"].(string)
	ddbKey, _ := params["Key"].(map[string]any)
	if ddbKey == nil {
		return nil, &core.InvalidParameterError{Field: "Key", Message: "Key is required"}
	}

	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{}, nil
	}

	key := runtime.UnmarshalDynamoDBItem(ddbKey)

	// Parse ExpressionAttributeValues for updates
	updates := make(map[string]any)
	if exprValues, ok := params["ExpressionAttributeValues"].(map[string]any); ok {
		if exprNames, ok := params["ExpressionAttributeNames"].(map[string]any); ok {
			for placeholder, attrVal := range exprValues {
				if vm, ok := attrVal.(map[string]any); ok {
					val := runtime.UnmarshalDynamoDBValue(vm)
					// Try to map the placeholder to a real attribute name
					namePlaceholder := "#" + placeholder[1:] // :val -> #val
					if realName, ok := exprNames[namePlaceholder]; ok {
						updates[realName.(string)] = val
					} else {
						updates[placeholder] = val
					}
				}
			}
		} else {
			for placeholder, attrVal := range exprValues {
				if vm, ok := attrVal.(map[string]any); ok {
					updates[placeholder] = runtime.UnmarshalDynamoDBValue(vm)
				}
			}
		}
	}

	item, err := tr.UpdateItem(tableName, key, updates)
	if err != nil {
		return nil, fmt.Errorf("UpdateItem: %w", err)
	}

	result := map[string]any{}
	if item != nil {
		result["Attributes"] = runtime.MarshalDynamoDBItem(item)
	}
	return result, nil
}

func (m *DynamoDBMapper) batchGetItem(params map[string]any, store *core.Store) (any, error) {
	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{"Responses": map[string]any{}, "UnprocessedKeys": map[string]any{}}, nil
	}

	requestItems, _ := params["RequestItems"].(map[string]any)

	responses := make(map[string]any)
	for tableName, req := range requestItems {
		if reqMap, ok := req.(map[string]any); ok {
			if keys, ok := reqMap["Keys"].([]any); ok {
				var ddbItems []any
				for _, k := range keys {
					if km, ok := k.(map[string]any); ok {
						// Use GetItemRaw to get exact format
						item, err := tr.GetItemRaw(tableName, km)
						if err != nil {
							return nil, fmt.Errorf("BatchGetItem: %w", err)
						}
						if item != nil {
							ddbItems = append(ddbItems, item)
						}
					}
				}
				if ddbItems != nil {
					responses[tableName] = ddbItems
				}
			}
		}
	}

	return map[string]any{
		"Responses":       responses,
		"UnprocessedKeys": map[string]any{},
	}, nil
}

func (m *DynamoDBMapper) batchWriteItem(params map[string]any, store *core.Store) (any, error) {
	tr := m.getTableRuntime(store)
	if tr == nil {
		return map[string]any{"UnprocessedItems": map[string]any{}}, nil
	}

	requestItems, _ := params["RequestItems"].(map[string]any)

	for tableName, reqs := range requestItems {
		if reqList, ok := reqs.([]any); ok {
			for _, req := range reqList {
				if reqMap, ok := req.(map[string]any); ok {
					if putReq, ok := reqMap["PutRequest"].(map[string]any); ok {
						if item, ok := putReq["Item"].(map[string]any); ok {
							// Use PutItemRaw for raw format preservation
							if err := tr.PutItemRaw(tableName, item); err != nil {
								return nil, fmt.Errorf("BatchWriteItem PutItem: %w", err)
							}
						}
					}
					if delReq, ok := reqMap["DeleteRequest"].(map[string]any); ok {
						if key, ok := delReq["Key"].(map[string]any); ok {
							// Use DeleteItemRaw since key is in DynamoDB format
							if err := tr.DeleteItemRaw(tableName, key); err != nil {
								return nil, fmt.Errorf("BatchWriteItem DeleteItem: %w", err)
							}
						}
					}
				}
			}
		}
	}

	return map[string]any{
		"UnprocessedItems": map[string]any{},
	}, nil
}

func (m *DynamoDBMapper) formatTableDescription(r *core.Resource, arn string, keySchema, attrDefs []any) map[string]any {
	tableName, _ := r.Spec["Name"].(string)
	billingMode, _ := r.Spec["BillingMode"].(string)
	status, _ := r.Status["TableStatus"].(string)

	itemCount := 0
	if v, ok := r.Outputs["ItemCount"].(int); ok {
		itemCount = v
	}
	tableSizeBytes := 0
	if v, ok := r.Outputs["TableSizeBytes"].(int); ok {
		tableSizeBytes = v
	}

	result := map[string]any{
		"TableName":             tableName,
		"TableArn":              arn,
		"TableStatus":           status,
		"TableId":               r.ID,
		"CreationDateTime":      r.CreatedAt.UTC().Format(time.RFC3339),
		"ItemCount":             itemCount,
		"TableSizeBytes":        tableSizeBytes,
		"KeySchema":             keySchema,
		"AttributeDefinitions":  attrDefs,
		"BillingModeSummary": map[string]any{
			"BillingMode": billingMode,
		},
		"ProvisionedThroughput": map[string]any{
			"ReadCapacityUnits":  0,
			"WriteCapacityUnits": 0,
			"NumberOfDecreasesToday": 0,
		},
	}

	return result
}
