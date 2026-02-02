package main

import (
	"os/exec"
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

func TestGenerateOverrideDefault(t *testing.T) {
	output := GenerateOverride(4566)

	expected := []string{
		`provider "aws"`,
		`skip_credentials_validation = true`,
		`skip_metadata_api_check     = true`,
		`skip_requesting_account_id  = false`,
		`s3_use_path_style = true`,
		`ec2                    = "http://localhost:4566"`,
		`ecs                    = "http://localhost:4566"`,
		`ecr                    = "http://localhost:4566"`,
		`elasticloadbalancingv2 = "http://localhost:4566"`,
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
