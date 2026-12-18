package protocol

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSONRequestAllPrefixes(t *testing.T) {
	tests := []struct {
		target  string
		service string
		action  string
	}{
		{"AmazonEC2ContainerRegistry_V20150921.DescribeRepositories", "ecr", "DescribeRepositories"},
		{"AmazonEC2ContainerRegistry_V20150921.CreateRepository", "ecr", "CreateRepository"},
	}

	for _, tc := range tests {
		t.Run(tc.target, func(t *testing.T) {
			req, _ := http.NewRequest("POST", "http://localhost/", strings.NewReader("{}"))
			req.Header.Set("X-Amz-Target", tc.target)
			jr, err := DecodeJSONRequest(req)
			if err != nil {
				t.Fatalf("DecodeJSONRequest: %v", err)
			}
			if jr.Service != tc.service {
				t.Errorf("Service = %q, want %q", jr.Service, tc.service)
			}
			if jr.Action != tc.action {
				t.Errorf("Action = %q, want %q", jr.Action, tc.action)
			}
		})
	}
}

func TestDecodeJSONRequestWithBody(t *testing.T) {
	body := `{"repositoryName":"game-server","tags":[{"Key":"env","Value":"prod"}]}`
	req, _ := http.NewRequest("POST", "http://localhost/", strings.NewReader(body))
	req.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921.CreateRepository")

	jr, err := DecodeJSONRequest(req)
	if err != nil {
		t.Fatalf("DecodeJSONRequest: %v", err)
	}
	if jr.Params["repositoryName"] != "game-server" {
		t.Errorf("repositoryName = %v", jr.Params["repositoryName"])
	}
}

func TestEncodeJSONResponse(t *testing.T) {
	w := httptest.NewRecorder()
	err := EncodeJSONResponse(w, "ecr", map[string]string{"status": "ok"})
	if err != nil {
		t.Fatalf("EncodeJSONResponse: %v", err)
	}
	if w.Header().Get("Content-Type") != "application/x-amz-json-1.1" {
		t.Errorf("Content-Type = %q", w.Header().Get("Content-Type"))
	}
}

func TestEncodeJSONError(t *testing.T) {
	w := httptest.NewRecorder()
	EncodeJSONError(w, "ecr", 404, "ResourceNotFoundException", "not found")

	if w.Code != 404 {
		t.Errorf("status = %d, want 404", w.Code)
	}

	var resp map[string]string
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["__type"] != "ResourceNotFoundException" {
		t.Errorf("__type = %q", resp["__type"])
	}
	if resp["message"] != "not found" {
		t.Errorf("message = %q", resp["message"])
	}
}
