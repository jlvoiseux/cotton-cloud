package mappers

import (
	"encoding/xml"
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type CloudWatchMapper struct{}

func NewCloudWatchMapper() *CloudWatchMapper {
	return &CloudWatchMapper{}
}

func (m *CloudWatchMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "PutMetricAlarm":
		return m.putMetricAlarm(params, store, id)
	case "DescribeAlarms":
		return m.describeAlarms(params, store, id)
	case "DeleteAlarms":
		return m.deleteAlarms(params, store)
	case "ListTagsForResource":
		return m.listTagsForResource(params, store)
	default:
		return nil, fmt.Errorf("CloudWatch action not implemented: %s", action)
	}
}

func (m *CloudWatchMapper) putMetricAlarm(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	alarmName, _ := params["AlarmName"].(string)
	if alarmName == "" {
		return nil, &core.InvalidParameterError{Field: "AlarmName", Message: "AlarmName is required"}
	}

	spec := map[string]any{
		"Name": alarmName,
	}

	if v, ok := params["Namespace"].(string); ok {
		spec["Namespace"] = v
	}
	if v, ok := params["MetricName"].(string); ok {
		spec["MetricName"] = v
	}
	if v, ok := params["Statistic"].(string); ok {
		spec["Statistic"] = v
	}
	if v, ok := params["ComparisonOperator"].(string); ok {
		spec["ComparisonOperator"] = v
	}
	if v, ok := params["Period"].(string); ok {
		// Period comes as string from query protocol
		spec["Period"] = parseInt(v)
	}
	if v, ok := params["EvaluationPeriods"].(string); ok {
		spec["EvaluationPeriods"] = parseInt(v)
	}
	if v, ok := params["Threshold"].(string); ok {
		spec["Threshold"] = parseInt(v)
	}

	// Parse dimensions from dot-notation: Dimensions.member.N.Name/Value
	var dims []map[string]any
	if dimensions, ok := params["Dimensions"].([]any); ok {
		for _, d := range dimensions {
			if m, ok := d.(map[string]any); ok {
				dims = append(dims, m)
			}
		}
	}
	if len(dims) > 0 {
		spec["Dimensions"] = dims
	}

	// Parse alarm actions
	if actions, ok := params["AlarmActions"].([]any); ok {
		var actionStrs []string
		for _, a := range actions {
			if s, ok := a.(string); ok {
				actionStrs = append(actionStrs, s)
			}
		}
		if len(actionStrs) > 0 {
			spec["AlarmActions"] = actionStrs
		}
	}

	// Check if alarm exists (update case)
	existing, err := store.GetByName("metric-alarm", alarmName)
	if err == nil {
		store.Update(existing.URN, spec)
		return nil, nil
	}

	r, err := store.Create("metric-alarm", alarmName, spec)
	if err != nil {
		return nil, err
	}

	arn := id.CloudWatchARN(alarmName)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", alarmName)

	return nil, nil
}

type DescribeAlarmsResult struct {
	XMLName      xml.Name          `xml:"DescribeAlarmsResult"`
	MetricAlarms CWMetricAlarmList `xml:"MetricAlarms"`
}

type CWMetricAlarmList struct {
	Members []CWMetricAlarm `xml:"member"`
}

type CWMetricAlarm struct {
	AlarmName          string `xml:"AlarmName"`
	AlarmArn           string `xml:"AlarmArn"`
	Namespace          string `xml:"Namespace,omitempty"`
	MetricName         string `xml:"MetricName,omitempty"`
	Statistic          string `xml:"Statistic,omitempty"`
	ComparisonOperator string `xml:"ComparisonOperator,omitempty"`
	Period             int    `xml:"Period,omitempty"`
	EvaluationPeriods  int    `xml:"EvaluationPeriods,omitempty"`
	Threshold          int    `xml:"Threshold,omitempty"`
	StateValue         string `xml:"StateValue"`
	ActionsEnabled     bool   `xml:"ActionsEnabled"`
}

func (m *CloudWatchMapper) describeAlarms(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	// Parse AlarmNames filter
	var alarmNames []string
	if names, ok := params["AlarmNames"].([]any); ok {
		for _, n := range names {
			if s, ok := n.(string); ok {
				alarmNames = append(alarmNames, s)
			}
		}
	}

	nameSet := make(map[string]bool)
	for _, n := range alarmNames {
		nameSet[n] = true
	}

	var alarms []CWMetricAlarm
	for _, r := range store.List("metric-alarm") {
		name, _ := r.Spec["Name"].(string)
		if len(nameSet) > 0 && !nameSet[name] {
			continue
		}

		alarm := CWMetricAlarm{
			AlarmName:      name,
			AlarmArn:       r.ProviderARN["aws"],
			ActionsEnabled: true,
		}
		if v, ok := r.Spec["Namespace"].(string); ok {
			alarm.Namespace = v
		}
		if v, ok := r.Spec["MetricName"].(string); ok {
			alarm.MetricName = v
		}
		if v, ok := r.Spec["Statistic"].(string); ok {
			alarm.Statistic = v
		}
		if v, ok := r.Spec["ComparisonOperator"].(string); ok {
			alarm.ComparisonOperator = v
		}
		if v, ok := r.Spec["Period"].(int); ok {
			alarm.Period = v
		}
		if v, ok := r.Spec["EvaluationPeriods"].(int); ok {
			alarm.EvaluationPeriods = v
		}
		if v, ok := r.Spec["Threshold"].(int); ok {
			alarm.Threshold = v
		}
		if v, ok := r.Status["StateValue"].(string); ok {
			alarm.StateValue = v
		}

		alarms = append(alarms, alarm)
	}

	return &DescribeAlarmsResult{
		MetricAlarms: CWMetricAlarmList{Members: alarms},
	}, nil
}

func (m *CloudWatchMapper) deleteAlarms(params map[string]any, store *core.Store) (any, error) {
	if names, ok := params["AlarmNames"].([]any); ok {
		for _, n := range names {
			name, _ := n.(string)
			r, err := store.GetByName("metric-alarm", name)
			if err != nil {
				continue
			}
			store.Delete(r.URN)
		}
	}
	return nil, nil
}

type DescribeTagsForResourceResult struct {
	XMLName xml.Name  `xml:"ListTagsForResourceResult"`
	Tags    CWTagList `xml:"Tags"`
}

type CWTagList struct {
	Members []CWTag `xml:"member"`
}

type CWTag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func (m *CloudWatchMapper) listTagsForResource(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["ResourceARN"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, &core.NotFoundError{URN: arn}
	}

	tags, _ := store.GetTags(r.URN)
	var tagList []CWTag
	for k, v := range tags {
		tagList = append(tagList, CWTag{Key: k, Value: v})
	}

	return &DescribeTagsForResourceResult{
		Tags: CWTagList{Members: tagList},
	}, nil
}
