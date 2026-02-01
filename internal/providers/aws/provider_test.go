package aws

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
)

func newTestStore() *core.Store {
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	return core.NewStore(reg)
}

func TestEC2NotImplemented(t *testing.T) {
	provider := NewAWSProvider("123456789012", "us-east-1")
	store := newTestStore()
	handler := provider.HTTPHandler(store)

	body := "Action=CreateVpc&Version=2016-11-15&CidrBlock=10.0.0.0/16"
	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/ec2/aws4_request, SignedHeaders=host, Signature=abc")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501", w.Code)
	}
	resp := w.Body.String()
	if !strings.Contains(resp, "NotImplemented") {
		t.Error("should contain NotImplemented error")
	}
	if !strings.Contains(resp, "CreateVpc") {
		t.Error("should reference the action")
	}
}

func TestECSNotImplemented(t *testing.T) {
	provider := NewAWSProvider("123456789012", "us-east-1")
	store := newTestStore()
	handler := provider.HTTPHandler(store)

	req := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/ecs/aws4_request, SignedHeaders=host, Signature=abc")
	req.Header.Set("X-Amz-Target", "AmazonEC2ContainerServiceV20141113.CreateCluster")
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501", w.Code)
	}
	resp := w.Body.String()
	if !strings.Contains(resp, "NotImplemented") {
		t.Error("should contain NotImplemented")
	}
}

func TestS3NotImplemented(t *testing.T) {
	provider := NewAWSProvider("123456789012", "us-east-1")
	store := newTestStore()
	handler := provider.HTTPHandler(store)

	req := httptest.NewRequest("PUT", "/my-bucket", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc")

	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501", w.Code)
	}
}
