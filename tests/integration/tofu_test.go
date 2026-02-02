package integration

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	awsprovider "github.com/jlvoiseux/cotton_cloud/internal/providers/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/mappers"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
	"github.com/jlvoiseux/cotton_cloud/internal/server"
)

func TestTofuFullCycle(t *testing.T) {
	if _, err := exec.LookPath("tofu"); err != nil {
		t.Skip("tofu not found in PATH, skipping integration test")
	}

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug})))

	// Start server on random port
	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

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
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(ctx)
	}()

	time.Sleep(100 * time.Millisecond)

	endpoint := fmt.Sprintf("http://localhost:%d", port)

	// Set up working directory: copy terraform files to temp dir
	infraDir := filepath.Join("..", "..", "third_party", "amazon-ecs-fullstack-app-terraform", "Infrastructure")
	absInfraDir, err := filepath.Abs(infraDir)
	if err != nil {
		t.Fatalf("abs path: %v", err)
	}

	tmpDir := t.TempDir()

	// Symlink modules and templates from the original
	entries, err := os.ReadDir(absInfraDir)
	if err != nil {
		t.Fatalf("read infra dir: %v", err)
	}
	for _, e := range entries {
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

	// Write provider_override.tf
	overrideTF := fmt.Sprintf(`provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = false

  endpoints {
    ec2                    = "%s"
    ecs                    = "%s"
    ecr                    = "%s"
    elbv2                  = "%s"
    iam                    = "%s"
    sts                    = "%s"
    s3                     = "%s"
    dynamodb               = "%s"
    cloudwatch             = "%s"
    cloudwatchlogs         = "%s"
    sns                    = "%s"
    codebuild              = "%s"
    codedeploy             = "%s"
    codepipeline           = "%s"
    appautoscaling         = "%s"
  }

  s3_use_path_style           = true
  s3_force_path_style         = true
}
`, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint,
		endpoint, endpoint, endpoint, endpoint, endpoint, endpoint,
		endpoint, endpoint, endpoint)

	if err := os.WriteFile(filepath.Join(tmpDir, "provider_override.tf"), []byte(overrideTF), 0644); err != nil {
		t.Fatalf("write override: %v", err)
	}

	// Write terraform.tfvars with required variables
	tfvars := `aws_profile       = "test"
aws_region        = "us-east-1"
environment_name  = "test"
github_token      = "ghp_dummy"
repository_owner  = "testowner"
repository_name   = "testrepo"
repository_branch = "main"
`
	if err := os.WriteFile(filepath.Join(tmpDir, "terraform.tfvars"), []byte(tfvars), 0644); err != nil {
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
	if !strings.Contains(out, "Terraform has been successfully initialized") && !strings.Contains(out, "OpenTofu has been successfully initialized") {
		t.Fatalf("tofu init unexpected output:\n%s", out)
	}

	// tofu plan
	t.Log("Running tofu plan...")
	out, err = runTofu("plan", "-no-color")
	if err != nil {
		t.Fatalf("tofu plan failed:\n%s\nerror: %v", out, err)
	}
	if !strings.Contains(out, "Plan:") {
		t.Fatalf("tofu plan output missing 'Plan:':\n%s", out)
	}
	// Verify plan shows resources to create (should be ~60+)
	if strings.Contains(out, "0 to add") {
		t.Fatalf("tofu plan shows 0 resources to add:\n%s", out)
	}
	t.Logf("Plan output (summary): %s", extractPlanSummary(out))

	// tofu apply
	t.Log("Running tofu apply...")
	out, err = runTofu("apply", "-auto-approve", "-no-color", "-parallelism=2")
	if err != nil {
		t.Fatalf("tofu apply failed:\n%s\nerror: %v", out, err)
	}
	if !strings.Contains(out, "Apply complete!") {
		t.Fatalf("tofu apply output missing 'Apply complete!':\n%s", out)
	}
	t.Logf("Apply output (summary): %s", extractApplySummary(out))

	// tofu plan again for idempotency
	t.Log("Running tofu plan (idempotency check)...")
	out, err = runTofu("plan", "-no-color", "-detailed-exitcode")
	if err != nil {
		// Exit code 2 means changes detected, which is a failure for idempotency
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 2 {
			t.Fatalf("tofu plan detected changes (not idempotent):\n%s", out)
		}
		t.Fatalf("tofu plan (idempotency) failed:\n%s\nerror: %v", out, err)
	}
	if !strings.Contains(out, "no changes") && !strings.Contains(out, "No changes") {
		t.Logf("Warning: idempotency check output:\n%s", out)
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
	t.Logf("Destroy output (summary): %s", extractDestroySummary(out))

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

func extractPlanSummary(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "Plan:") {
			return strings.TrimSpace(line)
		}
	}
	return "(no summary found)"
}

func extractApplySummary(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "Apply complete!") {
			return strings.TrimSpace(line)
		}
	}
	return "(no summary found)"
}

func extractDestroySummary(output string) string {
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, "Destroy complete!") {
			return strings.TrimSpace(line)
		}
	}
	return "(no summary found)"
}
