package mappers

import (
	"testing"
)

func TestSNSTopicLifecycle(t *testing.T) {
	m := NewSNSMapper()
	store := newTestStore()
	id := testIdentity()

	// Create topic
	result, err := m.Handle("CreateTopic", map[string]any{
		"Name": "my-topic",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateTopic error: %v", err)
	}
	topicResult := result.(*CreateTopicResult)
	if topicResult.TopicArn == "" {
		t.Error("TopicArn is empty")
	}

	// GetTopicAttributes
	attrResult, err := m.Handle("GetTopicAttributes", map[string]any{
		"TopicArn": topicResult.TopicArn,
	}, store, id)
	if err != nil {
		t.Fatalf("GetTopicAttributes error: %v", err)
	}
	attrs := attrResult.(*GetTopicAttributesResult)
	attrMap := make(map[string]string)
	for _, e := range attrs.Attributes.Entries {
		attrMap[e.Key] = e.Value
	}
	if attrMap["TopicArn"] != topicResult.TopicArn {
		t.Errorf("TopicArn attr = %q", attrMap["TopicArn"])
	}
	if attrMap["DisplayName"] != "" {
		t.Errorf("DisplayName = %q, want empty", attrMap["DisplayName"])
	}
	if attrMap["Owner"] != "123456789012" {
		t.Errorf("Owner = %q", attrMap["Owner"])
	}
	if attrMap["SubscriptionsConfirmed"] != "0" {
		t.Errorf("SubscriptionsConfirmed = %q", attrMap["SubscriptionsConfirmed"])
	}

	// Delete topic
	_, err = m.Handle("DeleteTopic", map[string]any{
		"TopicArn": topicResult.TopicArn,
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteTopic error: %v", err)
	}
}
