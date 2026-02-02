package mappers

import (
	"encoding/xml"
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type SNSMapper struct{}

func NewSNSMapper() *SNSMapper {
	return &SNSMapper{}
}

func (m *SNSMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreateTopic":
		return m.createTopic(params, store, id)
	case "GetTopicAttributes":
		return m.getTopicAttributes(params, store, id)
	case "DeleteTopic":
		return m.deleteTopic(params, store)
	case "ListTagsForResource":
		return m.listTagsForResource(params, store)
	case "TagResource":
		return m.tagResource(params, store)
	case "SetTopicAttributes":
		return m.setTopicAttributes(params, store)
	case "ListSubscriptionsByTopic":
		return m.listSubscriptionsByTopic()
	default:
		return nil, fmt.Errorf("SNS action not implemented: %s", action)
	}
}

type CreateTopicResult struct {
	XMLName  xml.Name `xml:"CreateTopicResult"`
	TopicArn string   `xml:"TopicArn"`
}

func (m *SNSMapper) createTopic(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["Name"].(string)
	if name == "" {
		return nil, &core.InvalidParameterError{Field: "Name", Message: "Name is required"}
	}

	r, err := store.Create("topic", name, map[string]any{
		"Name": name,
	})
	if err != nil {
		return nil, err
	}

	arn := id.SNSArn(name)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", name)

	// Parse tags from Attributes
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
		if len(tagMap) > 0 {
			store.SetTags(r.URN, tagMap)
		}
	}

	return &CreateTopicResult{TopicArn: arn}, nil
}

type GetTopicAttributesResult struct {
	XMLName    xml.Name      `xml:"GetTopicAttributesResult"`
	Attributes SNSAttributes `xml:"Attributes"`
}

type SNSAttributes struct {
	Entries []SNSAttributeEntry `xml:"entry"`
}

type SNSAttributeEntry struct {
	Key   string `xml:"key"`
	Value string `xml:"value"`
}

func (m *SNSMapper) getTopicAttributes(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	topicArn, _ := params["TopicArn"].(string)
	r, err := store.GetByProviderARN("aws", topicArn)
	if err != nil {
		return nil, &core.NotFoundError{URN: topicArn}
	}

	displayName := ""
	if v, ok := r.Spec["DisplayName"].(string); ok {
		displayName = v
	}
	owner := id.AccountID
	if v, ok := r.Outputs["Owner"].(string); ok {
		owner = v
	}

	attrs := []SNSAttributeEntry{
		{Key: "TopicArn", Value: topicArn},
		{Key: "DisplayName", Value: displayName},
		{Key: "Owner", Value: owner},
		{Key: "Policy", Value: fmt.Sprintf(`{"Version":"2012-10-17","Id":"__default_policy_ID","Statement":[]}`)},
		{Key: "SubscriptionsConfirmed", Value: "0"},
		{Key: "SubscriptionsPending", Value: "0"},
		{Key: "SubscriptionsDeleted", Value: "0"},
	}

	return &GetTopicAttributesResult{
		Attributes: SNSAttributes{Entries: attrs},
	}, nil
}

func (m *SNSMapper) deleteTopic(params map[string]any, store *core.Store) (any, error) {
	topicArn, _ := params["TopicArn"].(string)
	r, err := store.GetByProviderARN("aws", topicArn)
	if err != nil {
		return nil, &core.NotFoundError{URN: topicArn}
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	return nil, nil
}

type SNSListTagsResult struct {
	XMLName xml.Name   `xml:"ListTagsForResourceResult"`
	Tags    SNSTagList `xml:"Tags"`
}

type SNSTagList struct {
	Members []SNSTag `xml:"member"`
}

type SNSTag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func (m *SNSMapper) listTagsForResource(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["ResourceArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, &core.NotFoundError{URN: arn}
	}

	tags, _ := store.GetTags(r.URN)
	var tagList []SNSTag
	for k, v := range tags {
		tagList = append(tagList, SNSTag{Key: k, Value: v})
	}

	return &SNSListTagsResult{
		Tags: SNSTagList{Members: tagList},
	}, nil
}

func (m *SNSMapper) tagResource(params map[string]any, store *core.Store) (any, error) {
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

	return nil, nil
}

func (m *SNSMapper) setTopicAttributes(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["TopicArn"].(string)
	_, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, &core.NotFoundError{URN: arn}
	}
	// Accept and ignore attribute changes (Policy, DeliveryPolicy, etc.)
	return nil, nil
}

type ListSubscriptionsByTopicResult struct {
	XMLName       xml.Name `xml:"ListSubscriptionsByTopicResult"`
	Subscriptions struct{} `xml:"Subscriptions"`
}

func (m *SNSMapper) listSubscriptionsByTopic() (*ListSubscriptionsByTopicResult, error) {
	return &ListSubscriptionsByTopicResult{}, nil
}
