package mappers

import (
	"fmt"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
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
