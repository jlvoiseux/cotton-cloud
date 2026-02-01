package integration

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	awsprovider "github.com/jlvoiseux/cotton_cloud/internal/providers/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/mappers"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
	"github.com/jlvoiseux/cotton_cloud/internal/server"
)

func startTestServer(t *testing.T) (string, func()) {
	t.Helper()
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	provider := awsprovider.NewAWSProvider("123456789012", "us-east-1")
	provider.RegisterMapper("sts", mappers.NewSTSMapper())

	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	srv := server.New(store, provider, port)
	if err := srv.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}

	time.Sleep(50 * time.Millisecond)

	addr := fmt.Sprintf("http://localhost:%d", port)
	cleanup := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}
	return addr, cleanup
}

func awsRequest(t *testing.T, addr, service, body string, headers map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", addr+"/", strings.NewReader(body))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/%s/aws4_request, SignedHeaders=host, Signature=abc", service))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestEC2Returns501XML(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	status, body := awsRequest(t, addr, "ec2",
		"Action=CreateVpc&CidrBlock=10.0.0.0/16",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})

	if status != 501 {
		t.Errorf("status = %d, want 501", status)
	}
	if !strings.Contains(body, "NotImplemented") {
		t.Errorf("body should contain NotImplemented: %s", body)
	}
}

func TestECSReturns501JSON(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	status, body := awsRequest(t, addr, "ecs", "{}",
		map[string]string{
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.CreateCluster",
			"Content-Type":  "application/x-amz-json-1.1",
		})

	if status != 501 {
		t.Errorf("status = %d, want 501", status)
	}
	if !strings.Contains(body, "NotImplemented") {
		t.Errorf("body should contain NotImplemented: %s", body)
	}
}

func TestS3Returns501XML(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	req, _ := http.NewRequest("PUT", addr+"/test-bucket", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKID/20230101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=abc")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != 501 {
		t.Errorf("status = %d, want 501", resp.StatusCode)
	}
	if !strings.Contains(string(b), "NotImplemented") {
		t.Errorf("body should contain NotImplemented: %s", b)
	}
}

func TestSTSGetCallerIdentity(t *testing.T) {
	addr, cleanup := startTestServer(t)
	defer cleanup()

	status, body := awsRequest(t, addr, "sts",
		"Action=GetCallerIdentity",
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})

	if status != 200 {
		t.Fatalf("status = %d, want 200; body: %s", status, body)
	}
	if !strings.Contains(body, "123456789012") {
		t.Errorf("body should contain account ID: %s", body)
	}
	if !strings.Contains(body, "arn:aws:iam::123456789012:root") {
		t.Errorf("body should contain ARN: %s", body)
	}
}
