package core

import (
	"flag"
	"os"
	"strconv"
)

type Config struct {
	AWSPort      int
	Region       string
	AccountID    string
	LogLevel     string
	DataDir      string
	SourceDir    string
	SeedDir      string
	NoRuntime    bool
	ForceRebuild bool
	LBPortStart  int
	LBPortEnd    int
	AppPortStart int
	AppPortEnd   int
	RegistryPort int
	DockerHost   string
	OTelEndpoint string
}

func DefaultConfig() Config {
	return Config{
		AWSPort:      4566,
		Region:       "us-east-1",
		AccountID:    "123456789012",
		LogLevel:     "info",
		DataDir:      "",
		SourceDir:    "",
		SeedDir:      "",
		NoRuntime:    false,
		ForceRebuild: false,
		LBPortStart:  10000,
		LBPortEnd:    10999,
		AppPortStart: 11000,
		AppPortEnd:   11999,
		RegistryPort: 5111,
		DockerHost:   "",
		OTelEndpoint: "",
	}
}

func ParseConfig(args []string) (Config, error) {
	cfg := DefaultConfig()

	fs := flag.NewFlagSet("cotton_cloud", flag.ContinueOnError)
	fs.IntVar(&cfg.AWSPort, "aws-port", cfg.AWSPort, "AWS API port")
	fs.StringVar(&cfg.Region, "region", cfg.Region, "AWS region")
	fs.StringVar(&cfg.AccountID, "account-id", cfg.AccountID, "AWS account ID")
	fs.StringVar(&cfg.LogLevel, "log-level", cfg.LogLevel, "Log level")
	fs.StringVar(&cfg.DataDir, "data-dir", cfg.DataDir, "Data directory")
	fs.StringVar(&cfg.SourceDir, "source-dir", cfg.SourceDir, "Source directory")
	fs.StringVar(&cfg.SeedDir, "seed-dir", cfg.SeedDir, "Seed data directory")
	fs.BoolVar(&cfg.NoRuntime, "no-runtime", cfg.NoRuntime, "Disable runtime engine")
	fs.BoolVar(&cfg.ForceRebuild, "force-rebuild", cfg.ForceRebuild, "Force rebuild images")
	fs.IntVar(&cfg.LBPortStart, "lb-port-start", cfg.LBPortStart, "LB port range start")
	fs.IntVar(&cfg.LBPortEnd, "lb-port-end", cfg.LBPortEnd, "LB port range end")
	fs.IntVar(&cfg.AppPortStart, "app-port-start", cfg.AppPortStart, "App port range start")
	fs.IntVar(&cfg.AppPortEnd, "app-port-end", cfg.AppPortEnd, "App port range end")
	fs.IntVar(&cfg.RegistryPort, "registry-port", cfg.RegistryPort, "Registry port")
	fs.StringVar(&cfg.DockerHost, "docker-host", cfg.DockerHost, "Docker host")
	fs.StringVar(&cfg.OTelEndpoint, "otel-endpoint", cfg.OTelEndpoint, "OTel endpoint")

	if err := fs.Parse(args); err != nil {
		return cfg, err
	}

	// Apply env vars for any flag not explicitly set
	explicitly := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		explicitly[f.Name] = true
	})

	applyEnvString := func(flagName, envKey string, target *string) {
		if !explicitly[flagName] {
			if v := os.Getenv(envKey); v != "" {
				*target = v
			}
		}
	}
	applyEnvInt := func(flagName, envKey string, target *int) {
		if !explicitly[flagName] {
			if v := os.Getenv(envKey); v != "" {
				if n, err := strconv.Atoi(v); err == nil {
					*target = n
				}
			}
		}
	}
	applyEnvBool := func(flagName, envKey string, target *bool) {
		if !explicitly[flagName] {
			if v := os.Getenv(envKey); v != "" {
				if b, err := strconv.ParseBool(v); err == nil {
					*target = b
				}
			}
		}
	}

	applyEnvInt("aws-port", "COTTON_CLOUD_AWS_PORT", &cfg.AWSPort)
	applyEnvString("region", "COTTON_CLOUD_REGION", &cfg.Region)
	applyEnvString("account-id", "COTTON_CLOUD_ACCOUNT_ID", &cfg.AccountID)
	applyEnvString("log-level", "COTTON_CLOUD_LOG_LEVEL", &cfg.LogLevel)
	applyEnvString("data-dir", "COTTON_CLOUD_DATA_DIR", &cfg.DataDir)
	applyEnvString("source-dir", "COTTON_CLOUD_SOURCE_DIR", &cfg.SourceDir)
	applyEnvString("seed-dir", "COTTON_CLOUD_SEED_DIR", &cfg.SeedDir)
	applyEnvBool("no-runtime", "COTTON_CLOUD_NO_RUNTIME", &cfg.NoRuntime)
	applyEnvBool("force-rebuild", "COTTON_CLOUD_FORCE_REBUILD", &cfg.ForceRebuild)
	applyEnvInt("lb-port-start", "COTTON_CLOUD_LB_PORT_START", &cfg.LBPortStart)
	applyEnvInt("lb-port-end", "COTTON_CLOUD_LB_PORT_END", &cfg.LBPortEnd)
	applyEnvInt("app-port-start", "COTTON_CLOUD_APP_PORT_START", &cfg.AppPortStart)
	applyEnvInt("app-port-end", "COTTON_CLOUD_APP_PORT_END", &cfg.AppPortEnd)
	applyEnvInt("registry-port", "COTTON_CLOUD_REGISTRY_PORT", &cfg.RegistryPort)
	applyEnvString("docker-host", "COTTON_CLOUD_DOCKER_HOST", &cfg.DockerHost)
	applyEnvString("otel-endpoint", "COTTON_CLOUD_OTEL_ENDPOINT", &cfg.OTelEndpoint)

	return cfg, nil
}
