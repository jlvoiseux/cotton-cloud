package aws

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

func TestIDFormats(t *testing.T) {
	tests := []struct {
		name   string
		genFn  func() string
		prefix string
	}{
		{"VPC", GenerateVpcID, "vpc-"},
		{"Subnet", GenerateSubnetID, "subnet-"},
		{"SG", GenerateSGID, "sg-"},
		{"SGRule", GenerateSGRuleID, "sgr-"},
		{"IGW", GenerateIGWID, "igw-"},
		{"NAT", GenerateNATID, "nat-"},
		{"RTB", GenerateRTBID, "rtb-"},
		{"RTBAssoc", GenerateRTBAssocID, "rtbassoc-"},
		{"EIPAlloc", GenerateEIPAllocID, "eipalloc-"},
		{"ENI", GenerateENIID, "eni-"},
		{"CIDRAssoc", GenerateCIDRAssocID, "vpc-cidr-assoc-"},
		{"DHCPOpts", GenerateDHCPOptionsID, "dopt-"},
		{"ACL", GenerateACLID, "acl-"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.genFn()
			if !strings.HasPrefix(id, tc.prefix) {
				t.Errorf("ID %q should start with %q", id, tc.prefix)
			}
			suffix := strings.TrimPrefix(id, tc.prefix)
			if len(suffix) != 17 {
				t.Errorf("ID %q suffix length = %d, want 17", id, len(suffix))
			}
		})
	}
}

func TestARNFormats(t *testing.T) {
	id := NewAWSIdentity("123456789012", "us-east-1")

	tests := []struct {
		name     string
		arn      string
		contains string
	}{
		{"EC2", id.EC2ARN("vpc", "vpc-abc"), "arn:aws:ec2:us-east-1:123456789012:vpc/vpc-abc"},
		{"ELBv2", id.ELBv2ARN("loadbalancer/app/my-lb/123"), "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/my-lb/123"},
		{"ECS", id.ECSARN("cluster/my-cluster"), "arn:aws:ecs:us-east-1:123456789012:cluster/my-cluster"},
		{"IAM", id.IAMARN("role/my-role"), "arn:aws:iam::123456789012:role/my-role"},
		{"S3", id.S3ARN("my-bucket"), "arn:aws:s3:::my-bucket"},
		{"DynamoDB", id.DynamoDBARN("my-table"), "arn:aws:dynamodb:us-east-1:123456789012:table/my-table"},
		{"Logs", id.LogsARN("/ecs/my-app"), "arn:aws:logs:us-east-1:123456789012:log-group:/ecs/my-app:*"},
		{"SNS", id.SNSArn("my-topic"), "arn:aws:sns:us-east-1:123456789012:my-topic"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.arn != tc.contains {
				t.Errorf("ARN = %q, want %q", tc.arn, tc.contains)
			}
		})
	}
}

func TestErrorMapping(t *testing.T) {
	tests := []struct {
		err     error
		service string
		code    string
		status  int
	}{
		{&core.NotFoundError{URN: "x"}, "ec2", "InvalidParameterValue", 400},
		{&core.NotFoundError{URN: "x"}, "ecs", "ClusterNotFoundException", 400},
		{&core.NotFoundError{URN: "x"}, "iam", "NoSuchEntity", 404},
		{&core.NotFoundError{URN: "x"}, "s3", "NoSuchBucket", 404},
		{&core.NotFoundError{URN: "x"}, "dynamodb", "ResourceNotFoundException", 400},
		{&core.AlreadyExistsError{URN: "x"}, "ec2", "InvalidVpc.Conflict", 400},
		{&core.AlreadyExistsError{URN: "x"}, "iam", "EntityAlreadyExists", 409},
		{&core.DependencyError{URN: "a", DependentURN: "b"}, "ec2", "DependencyViolation", 400},
		{&core.InvalidParameterError{Field: "f", Message: "m"}, "ec2", "InvalidParameterValue", http.StatusBadRequest},
	}

	for _, tc := range tests {
		awsErr := MapCoreError(tc.err, tc.service)
		if awsErr.Code != tc.code {
			t.Errorf("service=%s err=%T: Code = %q, want %q", tc.service, tc.err, awsErr.Code, tc.code)
		}
		if awsErr.StatusCode != tc.status {
			t.Errorf("service=%s err=%T: Status = %d, want %d", tc.service, tc.err, awsErr.StatusCode, tc.status)
		}
	}
}

func TestTagRoundTrip(t *testing.T) {
	original := map[string]string{"env": "prod", "team": "infra"}

	// EC2 format
	ec2Tags := FormatEC2Tags(original)
	parsed := ParseEC2Tags(ec2TagsToAny(ec2Tags))
	if parsed["env"] != "prod" || parsed["team"] != "infra" {
		t.Errorf("EC2 round-trip failed: %v", parsed)
	}

	// ECS format
	ecsTags := FormatECSTags(original)
	parsedECS := ParseECSTags(ec2TagsToAny(ecsTags))
	if parsedECS["env"] != "prod" || parsedECS["team"] != "infra" {
		t.Errorf("ECS round-trip failed: %v", parsedECS)
	}
}

func TestParseTagSpecifications(t *testing.T) {
	specs := []any{
		map[string]any{
			"ResourceType": "vpc",
			"Tag": []any{
				map[string]any{"Key": "Name", "Value": "my-vpc"},
				map[string]any{"Key": "env", "Value": "prod"},
			},
		},
	}
	tags := ParseTagSpecifications(specs)
	if tags["Name"] != "my-vpc" {
		t.Errorf("Name = %q", tags["Name"])
	}
	if tags["env"] != "prod" {
		t.Errorf("env = %q", tags["env"])
	}
}

func ec2TagsToAny(tags []map[string]string) []any {
	result := make([]any, len(tags))
	for i, t := range tags {
		m := make(map[string]any, len(t))
		for k, v := range t {
			m[k] = v
		}
		result[i] = m
	}
	return result
}

func TestMapCoreErrorGeneric(t *testing.T) {
	err := errors.New("unknown error")
	awsErr := MapCoreError(err, "ec2")
	if awsErr.Code != "InternalError" {
		t.Errorf("Code = %q, want InternalError", awsErr.Code)
	}
	if awsErr.StatusCode != 500 {
		t.Errorf("Status = %d, want 500", awsErr.StatusCode)
	}
}
