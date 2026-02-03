package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuild(t *testing.T) {
	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = "../.."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}
}

func TestVersion(t *testing.T) {
	if Version == "" {
		t.Fatal("Version must not be empty")
	}
	if !strings.HasPrefix(Version, "0.") {
		t.Fatalf("unexpected version format: %s", Version)
	}
}

func TestGenerateTFVars(t *testing.T) {
	output := GenerateTFVars("us-east-1")

	requiredKeys := []string{
		"aws_profile",
		"aws_region",
		"environment_name",
		"github_token",
		"repository_owner",
		"repository_name",
		"repository_branch",
	}

	for _, key := range requiredKeys {
		if !strings.Contains(output, key) {
			t.Errorf("output missing key %q\ngot:\n%s", key, output)
		}
	}

	if !strings.Contains(output, `"us-east-1"`) {
		t.Errorf("region not set correctly in output:\n%s", output)
	}
}

func TestGenOverrideOutputDir(t *testing.T) {
	dir := t.TempDir()

	// Build the binary
	binPath := filepath.Join(dir, "cotton_cloud")
	cmd := exec.Command("go", "build", "-o", binPath, "./cmd/cotton_cloud")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	outputDir := filepath.Join(dir, "output")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		t.Fatal(err)
	}

	cmd = exec.Command(binPath, "gen-override", "--output-dir="+outputDir)
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gen-override failed: %v\n%s", err, out)
	}

	overrideData, err := os.ReadFile(filepath.Join(outputDir, "provider_override.tf"))
	if err != nil {
		t.Fatalf("provider_override.tf not written: %v", err)
	}
	if !strings.Contains(string(overrideData), `provider "aws"`) {
		t.Error("provider_override.tf missing provider block")
	}

	tfvarsData, err := os.ReadFile(filepath.Join(outputDir, "terraform.tfvars"))
	if err != nil {
		t.Fatalf("terraform.tfvars not written: %v", err)
	}
	if !strings.Contains(string(tfvarsData), "aws_region") {
		t.Error("terraform.tfvars missing aws_region")
	}
}

func TestGenerateOverrideDefault(t *testing.T) {
	output := GenerateOverride(4566)

	expected := []string{
		`provider "aws"`,
		`skip_credentials_validation = true`,
		`skip_metadata_api_check     = true`,
		`skip_requesting_account_id  = false`,
		`s3_use_path_style   = true`,
		`s3_force_path_style = true`,
		`ec2                    = "http://localhost:4566"`,
		`ecs                    = "http://localhost:4566"`,
		`ecr                    = "http://localhost:4566"`,
		`elbv2                  = "http://localhost:4566"`,
		`iam                    = "http://localhost:4566"`,
		`sts                    = "http://localhost:4566"`,
		`s3                     = "http://localhost:4566"`,
		`dynamodb               = "http://localhost:4566"`,
		`cloudwatch             = "http://localhost:4566"`,
		`cloudwatchlogs         = "http://localhost:4566"`,
		`sns                    = "http://localhost:4566"`,
		`codebuild              = "http://localhost:4566"`,
		`codedeploy             = "http://localhost:4566"`,
		`codepipeline           = "http://localhost:4566"`,
		`appautoscaling         = "http://localhost:4566"`,
	}

	for _, s := range expected {
		if !strings.Contains(output, s) {
			t.Errorf("output missing %q\ngot:\n%s", s, output)
		}
	}
}

func TestGenerateOverrideCustomPort(t *testing.T) {
	output := GenerateOverride(9999)

	if !strings.Contains(output, `"http://localhost:9999"`) {
		t.Errorf("custom port not used in output:\n%s", output)
	}
	if strings.Contains(output, "4566") {
		t.Errorf("default port should not appear in custom port output:\n%s", output)
	}
}
