package mappers

import (
	"fmt"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type LogsMapper struct{}

func NewLogsMapper() *LogsMapper {
	return &LogsMapper{}
}

func (m *LogsMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreateLogGroup":
		return m.createLogGroup(params, store, id)
	case "DescribeLogGroups":
		return m.describeLogGroups(params, store, id)
	case "DeleteLogGroup":
		return m.deleteLogGroup(params, store, id)
	case "PutRetentionPolicy":
		return m.putRetentionPolicy(params, store)
	case "ListTagsLogGroup":
		return m.listTagsLogGroup(params, store)
	case "TagLogGroup":
		return m.tagLogGroup(params, store)
	default:
		return nil, fmt.Errorf("Logs action not implemented: %s", action)
	}
}

func (m *LogsMapper) createLogGroup(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["logGroupName"].(string)
	if name == "" {
		return nil, &core.InvalidParameterError{Field: "logGroupName", Message: "logGroupName is required"}
	}

	r, err := store.Create("log-group", name, map[string]any{
		"Name": name,
	})
	if err != nil {
		return nil, err
	}

	arn := id.LogsARN(name)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", name)

	if tags, ok := params["tags"].(map[string]any); ok {
		tagMap := make(map[string]string)
		for k, v := range tags {
			if s, ok := v.(string); ok {
				tagMap[k] = s
			}
		}
		store.SetTags(r.URN, tagMap)
	}

	return map[string]any{}, nil
}

func (m *LogsMapper) describeLogGroups(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	prefix, _ := params["logGroupNamePrefix"].(string)

	var logGroups []map[string]any
	for _, r := range store.List("log-group") {
		name, _ := r.Spec["Name"].(string)
		if prefix != "" && !strings.HasPrefix(name, prefix) {
			continue
		}

		retentionDays := 0
		if v, ok := r.Spec["RetentionDays"].(int); ok {
			retentionDays = v
		}
		storedBytes := 0
		if v, ok := r.Outputs["StoredBytes"].(int); ok {
			storedBytes = v
		}

		lg := map[string]any{
			"logGroupName":      name,
			"arn":               r.ProviderARN["aws"],
			"creationTime":      r.CreatedAt.UnixMilli(),
			"storedBytes":       storedBytes,
			"metricFilterCount": 0,
		}
		if retentionDays > 0 {
			lg["retentionInDays"] = retentionDays
		}
		logGroups = append(logGroups, lg)
	}

	return map[string]any{
		"logGroups": logGroups,
	}, nil
}

func (m *LogsMapper) deleteLogGroup(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["logGroupName"].(string)
	r, err := store.GetByName("log-group", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return map[string]any{}, nil
}

func (m *LogsMapper) putRetentionPolicy(params map[string]any, store *core.Store) (any, error) {
	name, _ := params["logGroupName"].(string)
	r, err := store.GetByName("log-group", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	retention := 0
	if v, ok := params["retentionInDays"].(float64); ok {
		retention = int(v)
	}

	store.Update(r.URN, map[string]any{"RetentionDays": retention})
	return map[string]any{}, nil
}

func (m *LogsMapper) listTagsLogGroup(params map[string]any, store *core.Store) (any, error) {
	name, _ := params["logGroupName"].(string)
	r, err := store.GetByName("log-group", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	tags, _ := store.GetTags(r.URN)
	return map[string]any{
		"tags": tags,
	}, nil
}

func (m *LogsMapper) tagLogGroup(params map[string]any, store *core.Store) (any, error) {
	name, _ := params["logGroupName"].(string)
	r, err := store.GetByName("log-group", name)
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	if tags, ok := params["tags"].(map[string]any); ok {
		tagMap := make(map[string]string)
		for k, v := range tags {
			if s, ok := v.(string); ok {
				tagMap[k] = s
			}
		}
		store.SetTags(r.URN, tagMap)
	}

	return map[string]any{}, nil
}
