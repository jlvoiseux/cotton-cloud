package mappers

import (
	"encoding/xml"
	"fmt"
	"strconv"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

func parseFloat(s string) float64 {
	f, _ := strconv.ParseFloat(s, 64)
	return f
}

func extractMemberList(params map[string]any, key string) []any {
	if arr, ok := params[key].([]any); ok {
		return arr
	}
	if m, ok := params[key].(map[string]any); ok {
		if members, ok := m["member"].([]any); ok {
			return members
		}
	}
	return nil
}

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
		spec["Threshold"] = parseFloat(v)
	}
	if v, ok := params["AlarmDescription"].(string); ok {
		spec["AlarmDescription"] = v
	}

	// Parse dimensions from dot-notation: Dimensions.member.N.Name/Value
	var dims []map[string]any
	dimList := extractMemberList(params, "Dimensions")
	for _, d := range dimList {
		if m, ok := d.(map[string]any); ok {
			dims = append(dims, m)
		}
	}
	if len(dims) > 0 {
		spec["Dimensions"] = dims
	}

	// Parse alarm actions
	actionList := extractMemberList(params, "AlarmActions")
	var actionStrs []string
	for _, a := range actionList {
		if s, ok := a.(string); ok {
			actionStrs = append(actionStrs, s)
		}
	}
	if len(actionStrs) > 0 {
		spec["AlarmActions"] = actionStrs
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
	AlarmName          string          `xml:"AlarmName"`
	AlarmArn           string          `xml:"AlarmArn"`
	AlarmDescription   string          `xml:"AlarmDescription,omitempty"`
	Namespace          string          `xml:"Namespace,omitempty"`
	MetricName         string          `xml:"MetricName,omitempty"`
	Statistic          string          `xml:"Statistic,omitempty"`
	ComparisonOperator string          `xml:"ComparisonOperator,omitempty"`
	Period             int             `xml:"Period,omitempty"`
	EvaluationPeriods  int             `xml:"EvaluationPeriods,omitempty"`
	Threshold          float64         `xml:"Threshold,omitempty"`
	Dimensions         CWDimensionList `xml:"Dimensions"`
	StateValue         string          `xml:"StateValue"`
	ActionsEnabled     bool            `xml:"ActionsEnabled"`
}

type CWDimensionList struct {
	Members []CWDimension `xml:"member"`
}

type CWDimension struct {
	Name  string `xml:"Name"`
	Value string `xml:"Value"`
}

func (m *CloudWatchMapper) describeAlarms(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	// Parse AlarmNames filter (may come as []any or {"member": []any})
	var alarmNames []string
	if names, ok := params["AlarmNames"].([]any); ok {
		for _, n := range names {
			if s, ok := n.(string); ok {
				alarmNames = append(alarmNames, s)
			}
		}
	} else if nm, ok := params["AlarmNames"].(map[string]any); ok {
		if members, ok := nm["member"].([]any); ok {
			for _, n := range members {
				if s, ok := n.(string); ok {
					alarmNames = append(alarmNames, s)
				}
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
			StateValue:     "INSUFFICIENT_DATA",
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
		if v, ok := r.Spec["Threshold"].(float64); ok {
			alarm.Threshold = v
		} else if v, ok := r.Spec["Threshold"].(int); ok {
			alarm.Threshold = float64(v)
		}
		if v, ok := r.Spec["AlarmDescription"].(string); ok {
			alarm.AlarmDescription = v
		}
		if dims, ok := r.Spec["Dimensions"].([]map[string]any); ok {
			for _, d := range dims {
				dimName, _ := d["Name"].(string)
				dimValue, _ := d["Value"].(string)
				alarm.Dimensions.Members = append(alarm.Dimensions.Members, CWDimension{Name: dimName, Value: dimValue})
			}
		}

		alarms = append(alarms, alarm)
	}

	return &DescribeAlarmsResult{
		MetricAlarms: CWMetricAlarmList{Members: alarms},
	}, nil
}

func (m *CloudWatchMapper) deleteAlarms(params map[string]any, store *core.Store) (any, error) {
	names := extractMemberList(params, "AlarmNames")
	for _, n := range names {
		name, _ := n.(string)
		r, err := store.GetByName("metric-alarm", name)
		if err != nil {
			continue
		}
		store.Delete(r.URN)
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
