package protocol

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestS3ActionRouting(t *testing.T) {
	tests := []struct {
		method string
		path   string
		query  string
		action string
	}{
		{"PUT", "/my-bucket", "", "CreateBucket"},
		{"HEAD", "/my-bucket", "", "HeadBucket"},
		{"DELETE", "/my-bucket", "", "DeleteBucket"},
		{"GET", "/my-bucket", "list-type=2", "ListObjectsV2"},
		{"PUT", "/my-bucket/key.txt", "", "PutObject"},
		{"GET", "/my-bucket/key.txt", "", "GetObject"},
		{"HEAD", "/my-bucket/key.txt", "", "HeadObject"},
		{"DELETE", "/my-bucket/key.txt", "", "DeleteObject"},
		{"GET", "/my-bucket", "location", "GetBucketLocation"},
		{"GET", "/my-bucket", "acl", "GetBucketAcl"},
		{"GET", "/my-bucket", "policy", "GetBucketPolicy"},
		{"GET", "/my-bucket", "versioning", "GetBucketVersioning"},
		{"GET", "/my-bucket", "tagging", "GetBucketTagging"},
		{"GET", "/my-bucket", "cors", "GetBucketCors"},
		{"GET", "/my-bucket", "lifecycle", "GetBucketLifecycle"},
		{"GET", "/my-bucket", "logging", "GetBucketLogging"},
		{"GET", "/my-bucket", "replication", "GetBucketReplication"},
		{"GET", "/my-bucket", "encryption", "GetBucketEncryption"},
		{"GET", "/my-bucket", "requestPayment", "GetBucketRequestPayment"},
		{"GET", "/my-bucket", "accelerate", "GetBucketAccelerate"},
		{"GET", "/my-bucket", "object-lock", "GetBucketObjectLock"},
		{"PUT", "/my-bucket", "acl", "PutBucketAcl"},
		{"PUT", "/my-bucket", "tagging", "PutBucketTagging"},
	}

	for _, tc := range tests {
		t.Run(tc.action, func(t *testing.T) {
			url := "http://localhost" + tc.path
			if tc.query != "" {
				url += "?" + tc.query
			}
			req, _ := http.NewRequest(tc.method, url, nil)
			s3req := DecodeS3Request(req)
			if s3req.Action != tc.action {
				t.Errorf("Action = %q, want %q", s3req.Action, tc.action)
			}
		})
	}
}

func TestS3BucketNameExtraction(t *testing.T) {
	req, _ := http.NewRequest("GET", "http://localhost/my-bucket/some/key/path", nil)
	s3req := DecodeS3Request(req)
	if s3req.Bucket != "my-bucket" {
		t.Errorf("Bucket = %q, want my-bucket", s3req.Bucket)
	}
	if s3req.Key != "some/key/path" {
		t.Errorf("Key = %q, want some/key/path", s3req.Key)
	}
}

func TestEncodeS3Error(t *testing.T) {
	w := httptest.NewRecorder()
	EncodeS3Error(w, 404, "NoSuchBucket", "The specified bucket does not exist", "req-123", "my-bucket", "")
	body := w.Body.String()
	if w.Code != 404 {
		t.Errorf("status = %d, want 404", w.Code)
	}
	if w.Header().Get("x-amz-request-id") != "req-123" {
		t.Error("should set x-amz-request-id")
	}
	if !contains(body, "NoSuchBucket") {
		t.Error("should contain error code")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsString(s, substr))
}

func containsString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
