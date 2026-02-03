package integration

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/generate"
	awsprovider "github.com/jlvoiseux/cotton_cloud/internal/providers/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/mappers"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/server"
)

func TestTofuFullCycleWithRuntime(t *testing.T) {
	if _, err := exec.LookPath("tofu"); err != nil {
		t.Skip("tofu not found in PATH, skipping integration test")
	}
	if exec.Command("docker", "info").Run() != nil {
		t.Skip("Docker not available")
	}

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))

	// Start server with runtime
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	cfg := core.DefaultConfig()
	cfg.AWSPort = port
	absSourceDir, err := filepath.Abs(filepath.Join("..", "..", "third_party", "amazon-ecs-fullstack-app-terraform"))
	if err != nil {
		t.Fatalf("abs source dir: %v", err)
	}
	cfg.SourceDir = absSourceDir
	rm := runtime.NewRuntimeManager(&cfg)
	rm.CleanupOrphans()
	store.SetRuntime(rm)
	rm.StartStatusLoop(store)

	provider := awsprovider.NewAWSProvider("123456789012", "us-east-1")
	provider.RegisterMapper("sts", mappers.NewSTSMapper())
	provider.RegisterMapper("ec2", mappers.NewEC2Mapper())
	provider.RegisterMapper("iam", mappers.NewIAMMapper())
	provider.RegisterMapper("elbv2", mappers.NewELBv2Mapper())
	provider.RegisterMapper("ecs", mappers.NewECSMapper())
	provider.RegisterMapper("ecr", mappers.NewECRMapper())
	provider.RegisterMapper("s3", mappers.NewS3Mapper())
	provider.RegisterMapper("dynamodb", mappers.NewDynamoDBMapper())
	provider.RegisterMapper("logs", mappers.NewLogsMapper())
	provider.RegisterMapper("monitoring", mappers.NewCloudWatchMapper())
	provider.RegisterMapper("sns", mappers.NewSNSMapper())
	provider.RegisterMapper("codebuild", mappers.NewCodeBuildMapper())
	provider.RegisterMapper("codedeploy", mappers.NewCodeDeployMapper())
	provider.RegisterMapper("codepipeline", mappers.NewCodePipelineMapper())
	provider.RegisterMapper("application-autoscaling", mappers.NewAutoScalingMapper())

	srv := server.New(store, provider, port)
	if err := srv.Start(); err != nil {
		t.Fatalf("start server: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
		rm.Shutdown(store)
	}()

	time.Sleep(100 * time.Millisecond)

	// Set up working directory
	infraDir := filepath.Join("..", "..", "third_party", "amazon-ecs-fullstack-app-terraform", "Infrastructure")
	absInfraDir, err := filepath.Abs(infraDir)
	if err != nil {
		t.Fatalf("abs path: %v", err)
	}

	tmpDir := t.TempDir()

	entries, err := os.ReadDir(absInfraDir)
	if err != nil {
		t.Fatalf("read infra dir: %v", err)
	}
	skipFiles := map[string]bool{
		".terraform":              true,
		".terraform.lock.hcl":     true,
		"terraform.tfstate":       true,
		"terraform.tfstate.backup": true,
		"provider_override.tf":    true,
		"terraform.tfvars":        true,
	}
	for _, e := range entries {
		if skipFiles[e.Name()] {
			continue
		}
		src := filepath.Join(absInfraDir, e.Name())
		dst := filepath.Join(tmpDir, e.Name())
		if e.IsDir() {
			if err := os.Symlink(src, dst); err != nil {
				t.Fatalf("symlink %s: %v", e.Name(), err)
			}
		} else {
			data, err := os.ReadFile(src)
			if err != nil {
				t.Fatalf("read %s: %v", e.Name(), err)
			}
			if err := os.WriteFile(dst, data, 0644); err != nil {
				t.Fatalf("write %s: %v", e.Name(), err)
			}
		}
	}

	// Write provider_override.tf and terraform.tfvars using the same generator as the CLI
	if err := os.WriteFile(filepath.Join(tmpDir, "provider_override.tf"), []byte(generate.Override(port)), 0644); err != nil {
		t.Fatalf("write override: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "terraform.tfvars"), []byte(generate.TFVars("us-east-1")), 0644); err != nil {
		t.Fatalf("write tfvars: %v", err)
	}

	runTofu := func(args ...string) (string, error) {
		cmd := exec.Command("tofu", args...)
		cmd.Dir = tmpDir
		cmd.Env = append(os.Environ(),
			"AWS_ACCESS_KEY_ID=test",
			"AWS_SECRET_ACCESS_KEY=test",
			"AWS_DEFAULT_REGION=us-east-1",
			"TF_LOG=ERROR",
		)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// tofu init
	t.Log("Running tofu init...")
	out, err := runTofu("init", "-no-color")
	if err != nil {
		t.Fatalf("tofu init failed:\n%s\nerror: %v", out, err)
	}

	// tofu apply
	t.Log("Running tofu apply...")
	out, err = runTofu("apply", "-auto-approve", "-no-color", "-parallelism=2")
	if err != nil {
		t.Fatalf("tofu apply failed:\n%s\nerror: %v", out, err)
	}
	if !strings.Contains(out, "Apply complete!") {
		t.Fatalf("tofu apply output missing 'Apply complete!':\n%s", out)
	}
	t.Logf("Apply: %s", extractApplySummary(out))

	// Verify Docker containers running with cotton- prefix
	dockerOut, err := exec.Command("docker", "ps", "--filter", "name=cotton-", "--format", "{{.Names}}").Output()
	if err != nil {
		t.Fatalf("docker ps: %v", err)
	}
	containerNames := strings.TrimSpace(string(dockerOut))
	if containerNames == "" {
		t.Log("Warning: no cotton- containers found running (images may not be available)")
	} else {
		t.Logf("Running containers: %s", containerNames)
	}

	// Verify Docker networks with cotton- prefix
	netOut, err := exec.Command("docker", "network", "ls", "--filter", "name=cotton-", "--format", "{{.Name}}").Output()
	if err != nil {
		t.Fatalf("docker network ls: %v", err)
	}
	networkNames := strings.TrimSpace(string(netOut))
	if networkNames != "" {
		t.Logf("Docker networks: %s", networkNames)
	}

	// Verify LB proxies are listening
	// Note: DNSName contains "host.docker.internal:PORT" for container use,
	// but tests run on the host, so we replace with "localhost"
	toHostURL := func(dns string) string {
		return strings.Replace(dns, "host.docker.internal", "localhost", 1)
	}

	lbs := store.List("load-balancer")
	for _, lb := range lbs {
		if dns, ok := lb.Outputs["DNSName"].(string); ok && dns != "" {
			lbURL := fmt.Sprintf("http://%s/", toHostURL(dns))
			resp, err := http.Get(lbURL)
			if err == nil {
				resp.Body.Close()
				t.Logf("LB %s responded with status %d", lbURL, resp.StatusCode)
			} else {
				t.Logf("LB %s not reachable: %v", lbURL, err)
			}
		}
	}

	// Verify webapp endpoints are reachable
	// The client LB serves the frontend at /, the server LB serves the API at /api/...
	type endpointCheck struct {
		url        string
		wantStatus int
	}
	var endpointChecks []endpointCheck
	for _, lb := range lbs {
		if dns, ok := lb.Outputs["DNSName"].(string); ok && dns != "" {
			base := fmt.Sprintf("http://%s", toHostURL(dns))
			name, _ := lb.Spec["Name"].(string)
			if strings.Contains(name, "cli") {
				endpointChecks = append(endpointChecks,
					endpointCheck{url: base, wantStatus: http.StatusOK},
					endpointCheck{url: base + "/main", wantStatus: http.StatusOK},
				)
			} else {
				endpointChecks = append(endpointChecks,
					endpointCheck{url: base, wantStatus: http.StatusNotFound},
					endpointCheck{url: base + "/api/getAllProducts", wantStatus: http.StatusOK},
				)
			}
		}
	}

	if len(endpointChecks) > 0 {
		client := &http.Client{Timeout: 5 * time.Second}
		for _, check := range endpointChecks {
			var lastErr error
			for attempt := 0; attempt < 30; attempt++ {
				resp, err := client.Get(check.url)
				if err == nil {
					if resp.StatusCode == check.wantStatus {
						// For API endpoints, verify response is JSON not HTML
						if strings.Contains(check.url, "/api/") {
							ct := resp.Header.Get("Content-Type")
							body, _ := io.ReadAll(resp.Body)
							resp.Body.Close()
							if !strings.Contains(ct, "json") {
								lastErr = fmt.Errorf("expected JSON content-type, got %q; body: %s", ct, string(body[:min(len(body), 200)]))
								time.Sleep(2 * time.Second)
								continue
							}
						} else {
							resp.Body.Close()
						}
						t.Logf("Endpoint %s returned %d as expected after %d attempts", check.url, resp.StatusCode, attempt+1)
						lastErr = nil
						break
					}
					resp.Body.Close()
					lastErr = fmt.Errorf("got status %d, want %d", resp.StatusCode, check.wantStatus)
				} else {
					lastErr = err
				}
				time.Sleep(2 * time.Second)
			}
			if lastErr != nil {
				t.Errorf("Endpoint %s not reachable with expected status after retries: %v", check.url, lastErr)
			}
		}
	}

	// tofu plan — idempotency
	t.Log("Running tofu plan (idempotency check)...")
	out, err = runTofu("plan", "-no-color", "-detailed-exitcode")
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 2 {
			t.Fatalf("tofu plan detected changes (not idempotent):\n%s", out)
		}
		t.Fatalf("tofu plan (idempotency) failed:\n%s\nerror: %v", out, err)
	}

	// tofu destroy
	t.Log("Running tofu destroy...")
	out, err = runTofu("destroy", "-auto-approve", "-no-color")
	if err != nil {
		t.Fatalf("tofu destroy failed:\n%s\nerror: %v", out, err)
	}
	if !strings.Contains(out, "Destroy complete!") {
		t.Fatalf("tofu destroy output missing 'Destroy complete!':\n%s", out)
	}
	t.Logf("Destroy: %s", extractDestroySummary(out))

	// Verify all Docker resources cleaned up
	dockerOut, _ = exec.Command("docker", "ps", "-a", "--filter", "name=cotton-", "-q").Output()
	if ids := strings.TrimSpace(string(dockerOut)); ids != "" {
		t.Errorf("containers still present after destroy: %s", ids)
		// Force cleanup
		for _, id := range strings.Split(ids, "\n") {
			exec.Command("docker", "rm", "-f", id).Run()
		}
	}

	netOut, _ = exec.Command("docker", "network", "ls", "--filter", "name=cotton-", "--format", "{{.Name}}").Output()
	if names := strings.TrimSpace(string(netOut)); names != "" {
		t.Errorf("networks still present after destroy: %s", names)
		for _, name := range strings.Split(names, "\n") {
			exec.Command("docker", "network", "rm", name).Run()
		}
	}

	// Verify store is empty
	allTypes := []string{
		"vpc", "subnet", "security-group", "internet-gateway", "nat-gateway",
		"route-table", "elastic-ip", "load-balancer", "target-group", "listener",
		"role", "policy", "policy-binding", "container-cluster", "task-definition",
		"container-service", "container-registry", "bucket", "table", "log-group",
		"metric-alarm", "topic", "build-project", "deploy-application", "deploy-group",
		"pipeline", "scaling-target", "scaling-policy",
	}
	remaining := 0
	for _, rt := range allTypes {
		remaining += len(store.List(rt))
	}
	if remaining != 0 {
		t.Errorf("store not empty after destroy: %d resources remaining", remaining)
		for _, rt := range allTypes {
			for _, r := range store.List(rt) {
				t.Logf("  remaining: %s %s", r.Type, r.Name)
			}
		}
	}
}
