package protocol

import (
	"net/http"
	"testing"
)

func TestParseSigV4(t *testing.T) {
	tests := []struct {
		name            string
		auth            string
		expectedService string
		expectedRegion  string
	}{
		{
			name:            "EC2",
			auth:            "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/ec2/aws4_request, SignedHeaders=host, Signature=abc",
			expectedService: "ec2",
			expectedRegion:  "us-east-1",
		},
		{
			name:            "ECS",
			auth:            "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-west-2/ecs/aws4_request, SignedHeaders=host, Signature=abc",
			expectedService: "ecs",
			expectedRegion:  "us-west-2",
		},
		{
			name:            "S3",
			auth:            "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc",
			expectedService: "s3",
			expectedRegion:  "us-east-1",
		},
		{
			name:            "IAM",
			auth:            "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/iam/aws4_request, SignedHeaders=host, Signature=abc",
			expectedService: "iam",
			expectedRegion:  "us-east-1",
		},
		{
			name:            "ELBv2",
			auth:            "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/elasticloadbalancing/aws4_request, SignedHeaders=host, Signature=abc",
			expectedService: "elasticloadbalancing",
			expectedRegion:  "us-east-1",
		},
		{
			name:            "DynamoDB",
			auth:            "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/dynamodb/aws4_request, SignedHeaders=host, Signature=abc",
			expectedService: "dynamodb",
			expectedRegion:  "us-east-1",
		},
		{
			name:            "CloudWatch Logs",
			auth:            "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/logs/aws4_request, SignedHeaders=host, Signature=abc",
			expectedService: "logs",
			expectedRegion:  "us-east-1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest("POST", "http://localhost/", nil)
			req.Header.Set("Authorization", tc.auth)
			info := ParseSigV4(req)
			if info.Service != tc.expectedService {
				t.Errorf("Service = %q, want %q", info.Service, tc.expectedService)
			}
			if info.Region != tc.expectedRegion {
				t.Errorf("Region = %q, want %q", info.Region, tc.expectedRegion)
			}
		})
	}
}

func TestParseSigV4MalformedHeader(t *testing.T) {
	req, _ := http.NewRequest("POST", "http://localhost/", nil)
	req.Header.Set("Authorization", "Bearer some-token")
	info := ParseSigV4(req)
	if info.Service != "" {
		t.Errorf("Service = %q, want empty for malformed header", info.Service)
	}
}

func TestParseSigV4FallbackXAmzTarget(t *testing.T) {
	req, _ := http.NewRequest("POST", "http://localhost/", nil)
	req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113.CreateCluster")
	info := ParseSigV4(req)
	if info.Service != "ecs" {
		t.Errorf("Service = %q, want 'ecs' from X-Amz-Target fallback", info.Service)
	}
}

func TestRequestIDFormat(t *testing.T) {
	id := GenerateRequestID()
	if len(id) == 0 {
		t.Fatal("request ID should not be empty")
	}
	// Should look like a UUID-ish format
	if id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		t.Errorf("unexpected request ID format: %s", id)
	}
}
