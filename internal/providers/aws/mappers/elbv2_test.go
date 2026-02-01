package mappers

import (
	"strings"
	"testing"
)

func createTestVpcWithSubnets(t *testing.T, store interface{ List(string) []*interface{} }) (string, string, string) {
	// This helper is not needed as we use the ec2 mapper directly
	return "", "", ""
}

func TestELBv2CreateLB(t *testing.T) {
	ec2 := NewEC2Mapper()
	m := NewELBv2Mapper()
	store := newTestStore()
	id := testIdentity()

	// Setup VPC + subnets + SG via EC2 mapper
	vpcResult, _ := ec2.Handle("CreateVpc", map[string]any{"CidrBlock": "10.0.0.0/16"}, store, id)
	vpcID := vpcResult.(*CreateVpcResult).VpcId

	sub1Result, _ := ec2.Handle("CreateSubnet", map[string]any{
		"VpcId": vpcID, "CidrBlock": "10.0.1.0/24", "AvailabilityZone": "us-east-1a",
	}, store, id)
	sub1ID := sub1Result.(*CreateSubnetResult).SubnetId

	sub2Result, _ := ec2.Handle("CreateSubnet", map[string]any{
		"VpcId": vpcID, "CidrBlock": "10.0.2.0/24", "AvailabilityZone": "us-east-1b",
	}, store, id)
	sub2ID := sub2Result.(*CreateSubnetResult).SubnetId

	sgResult, _ := ec2.Handle("CreateSecurityGroup", map[string]any{
		"VpcId": vpcID, "GroupName": "lb-sg", "GroupDescription": "LB SG",
	}, store, id)
	sgID := sgResult.(*CreateSecurityGroupResult).GroupId

	// Create LB
	result, err := m.Handle("CreateLoadBalancer", map[string]any{
		"Name":           "my-lb",
		"Subnets":        []any{sub1ID, sub2ID},
		"SecurityGroups": []any{sgID},
		"Scheme":         "internet-facing",
		"Type":           "application",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateLoadBalancer error: %v", err)
	}
	lb := result.(*CreateLBResult)
	if len(lb.LoadBalancers.Members) != 1 {
		t.Fatalf("expected 1 LB, got %d", len(lb.LoadBalancers.Members))
	}
	lbItem := lb.LoadBalancers.Members[0]
	if !strings.Contains(lbItem.LoadBalancerArn, "loadbalancer/app/my-lb") {
		t.Errorf("ARN format wrong: %q", lbItem.LoadBalancerArn)
	}
	if lbItem.DNSName == "" {
		t.Error("DNSName is empty")
	}

	// Describe LB attributes
	attrResult, err := m.Handle("DescribeLoadBalancerAttributes", map[string]any{
		"LoadBalancerArn": lbItem.LoadBalancerArn,
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeLBAttributes error: %v", err)
	}
	attrs := attrResult.(*LBAttributesResult)
	if len(attrs.Attributes.Members) == 0 {
		t.Error("expected LB attributes")
	}

	// Create TG
	tgResult, err := m.Handle("CreateTargetGroup", map[string]any{
		"Name":       "my-tg",
		"Port":       80,
		"Protocol":   "HTTP",
		"VpcId":      vpcID,
		"TargetType": "ip",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateTargetGroup error: %v", err)
	}
	tg := tgResult.(*CreateTGResult)
	tgARN := tg.TargetGroups.Members[0].TargetGroupArn

	// Describe TG attributes
	tgAttrResult, err := m.Handle("DescribeTargetGroupAttributes", map[string]any{
		"TargetGroupArn": tgARN,
	}, store, id)
	if err != nil {
		t.Fatalf("DescribeTGAttributes error: %v", err)
	}
	tgAttrs := tgAttrResult.(*TGAttributesResult)
	if len(tgAttrs.Attributes.Members) == 0 {
		t.Error("expected TG attributes")
	}

	// Create listener
	listenerResult, err := m.Handle("CreateListener", map[string]any{
		"LoadBalancerArn": lbItem.LoadBalancerArn,
		"Port":            80,
		"Protocol":        "HTTP",
		"DefaultActions":  []any{map[string]any{"Type": "forward", "TargetGroupArn": tgARN}},
	}, store, id)
	if err != nil {
		t.Fatalf("CreateListener error: %v", err)
	}
	listener := listenerResult.(*CreateListenerResult)
	if len(listener.Listeners.Members) != 1 {
		t.Fatalf("expected 1 listener, got %d", len(listener.Listeners.Members))
	}
	if listener.Listeners.Members[0].Port != 80 {
		t.Errorf("listener port = %d, want 80", listener.Listeners.Members[0].Port)
	}

	// Tag round-trip
	_, err = m.Handle("AddTags", map[string]any{
		"ResourceArns": []any{lbItem.LoadBalancerArn},
		"Tags":         []any{map[string]any{"Key": "env", "Value": "test"}},
	}, store, id)
	if err != nil {
		t.Fatalf("AddTags error: %v", err)
	}

	tagResult, _ := m.Handle("DescribeTags", map[string]any{
		"ResourceArns": []any{lbItem.LoadBalancerArn},
	}, store, id)
	tags := tagResult.(*DescribeTagsResult)
	if len(tags.TagDescriptions.Members) != 1 || len(tags.TagDescriptions.Members[0].Tags.Members) != 1 {
		t.Error("expected 1 tag on LB")
	}
}
