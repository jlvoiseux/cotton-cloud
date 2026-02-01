package core

import (
	"os"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg.AWSPort != 4566 {
		t.Errorf("AWSPort = %d, want 4566", cfg.AWSPort)
	}
	if cfg.Region != "us-east-1" {
		t.Errorf("Region = %q, want %q", cfg.Region, "us-east-1")
	}
	if cfg.AccountID != "123456789012" {
		t.Errorf("AccountID = %q, want %q", cfg.AccountID, "123456789012")
	}
	if cfg.LogLevel != "info" {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, "info")
	}
	if cfg.DataDir != "" {
		t.Errorf("DataDir = %q, want empty", cfg.DataDir)
	}
	if cfg.SourceDir != "" {
		t.Errorf("SourceDir = %q, want empty", cfg.SourceDir)
	}
	if cfg.SeedDir != "" {
		t.Errorf("SeedDir = %q, want empty", cfg.SeedDir)
	}
	if cfg.NoRuntime != false {
		t.Errorf("NoRuntime = %v, want false", cfg.NoRuntime)
	}
	if cfg.ForceRebuild != false {
		t.Errorf("ForceRebuild = %v, want false", cfg.ForceRebuild)
	}
	if cfg.LBPortStart != 10000 {
		t.Errorf("LBPortStart = %d, want 10000", cfg.LBPortStart)
	}
	if cfg.LBPortEnd != 10999 {
		t.Errorf("LBPortEnd = %d, want 10999", cfg.LBPortEnd)
	}
	if cfg.AppPortStart != 11000 {
		t.Errorf("AppPortStart = %d, want 11000", cfg.AppPortStart)
	}
	if cfg.AppPortEnd != 11999 {
		t.Errorf("AppPortEnd = %d, want 11999", cfg.AppPortEnd)
	}
	if cfg.RegistryPort != 5111 {
		t.Errorf("RegistryPort = %d, want 5111", cfg.RegistryPort)
	}
	if cfg.DockerHost != "" {
		t.Errorf("DockerHost = %q, want empty", cfg.DockerHost)
	}
	if cfg.OTelEndpoint != "" {
		t.Errorf("OTelEndpoint = %q, want empty", cfg.OTelEndpoint)
	}
}

func TestParseConfigDefaults(t *testing.T) {
	cfg, err := ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig() error: %v", err)
	}
	if cfg.AWSPort != 4566 {
		t.Errorf("AWSPort = %d, want 4566", cfg.AWSPort)
	}
	if cfg.Region != "us-east-1" {
		t.Errorf("Region = %q, want %q", cfg.Region, "us-east-1")
	}
}

func TestParseConfigFlags(t *testing.T) {
	args := []string{
		"--aws-port", "9999",
		"--region", "eu-west-1",
		"--account-id", "999999999999",
		"--log-level", "debug",
		"--no-runtime",
		"--lb-port-start", "20000",
		"--otel-endpoint", "localhost:4317",
	}
	cfg, err := ParseConfig(args)
	if err != nil {
		t.Fatalf("ParseConfig() error: %v", err)
	}
	if cfg.AWSPort != 9999 {
		t.Errorf("AWSPort = %d, want 9999", cfg.AWSPort)
	}
	if cfg.Region != "eu-west-1" {
		t.Errorf("Region = %q, want %q", cfg.Region, "eu-west-1")
	}
	if cfg.AccountID != "999999999999" {
		t.Errorf("AccountID = %q, want %q", cfg.AccountID, "999999999999")
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, "debug")
	}
	if cfg.NoRuntime != true {
		t.Errorf("NoRuntime = %v, want true", cfg.NoRuntime)
	}
	if cfg.LBPortStart != 20000 {
		t.Errorf("LBPortStart = %d, want 20000", cfg.LBPortStart)
	}
	if cfg.OTelEndpoint != "localhost:4317" {
		t.Errorf("OTelEndpoint = %q, want %q", cfg.OTelEndpoint, "localhost:4317")
	}
}

func TestParseConfigEnvVars(t *testing.T) {
	os.Setenv("COTTON_CLOUD_AWS_PORT", "7777")
	os.Setenv("COTTON_CLOUD_REGION", "ap-southeast-1")
	os.Setenv("COTTON_CLOUD_NO_RUNTIME", "true")
	os.Setenv("COTTON_CLOUD_SOURCE_DIR", "/tmp/src")
	defer func() {
		os.Unsetenv("COTTON_CLOUD_AWS_PORT")
		os.Unsetenv("COTTON_CLOUD_REGION")
		os.Unsetenv("COTTON_CLOUD_NO_RUNTIME")
		os.Unsetenv("COTTON_CLOUD_SOURCE_DIR")
	}()

	cfg, err := ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig() error: %v", err)
	}
	if cfg.AWSPort != 7777 {
		t.Errorf("AWSPort = %d, want 7777", cfg.AWSPort)
	}
	if cfg.Region != "ap-southeast-1" {
		t.Errorf("Region = %q, want %q", cfg.Region, "ap-southeast-1")
	}
	if cfg.NoRuntime != true {
		t.Errorf("NoRuntime = %v, want true", cfg.NoRuntime)
	}
	if cfg.SourceDir != "/tmp/src" {
		t.Errorf("SourceDir = %q, want %q", cfg.SourceDir, "/tmp/src")
	}
}

func TestParseConfigFlagOverridesEnv(t *testing.T) {
	os.Setenv("COTTON_CLOUD_REGION", "ap-southeast-1")
	os.Setenv("COTTON_CLOUD_AWS_PORT", "7777")
	defer func() {
		os.Unsetenv("COTTON_CLOUD_REGION")
		os.Unsetenv("COTTON_CLOUD_AWS_PORT")
	}()

	cfg, err := ParseConfig([]string{"--region", "eu-central-1", "--aws-port", "5555"})
	if err != nil {
		t.Fatalf("ParseConfig() error: %v", err)
	}
	if cfg.Region != "eu-central-1" {
		t.Errorf("Region = %q, want %q (flag should override env)", cfg.Region, "eu-central-1")
	}
	if cfg.AWSPort != 5555 {
		t.Errorf("AWSPort = %d, want 5555 (flag should override env)", cfg.AWSPort)
	}
}

func TestParseConfigEnvOverridesDefault(t *testing.T) {
	os.Setenv("COTTON_CLOUD_LOG_LEVEL", "debug")
	defer os.Unsetenv("COTTON_CLOUD_LOG_LEVEL")

	cfg, err := ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig() error: %v", err)
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel = %q, want %q (env should override default)", cfg.LogLevel, "debug")
	}
}
