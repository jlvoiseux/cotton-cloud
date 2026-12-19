package app

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	// Instance prefixes every Docker object and labels it, so two instances
	// (a test run next to a dev one) never touch each other's objects.
	Instance  string
	Listen    string // AWS API address
	DataDir   string // state.db and generated files
	Region    string
	AccountID string
	LogLevel  string
	S3Port    int // S3 store on the Mac (0 picks a free port)
	// RegistryPort is ECR's registry on the Mac. Repository URIs and every
	// cluster's mirror config name it, so it must stay fixed. 0 picks a
	// random port, which docker push cannot reach on Docker Desktop (the
	// port differs inside its VM): for tests of the API only.
	RegistryPort int
	// Observability runs the CloudWatch stack (Prometheus, Loki,
	// Alertmanager, Grafana) and database exporters.
	Observability bool
	GrafanaPort   int // Grafana on the Mac (0 picks a free port)
	// ConsolePort is the web console on the Mac (0 picks a free port, -1
	// turns it off).
	ConsolePort int
}

// ParseFlags reads flags, with COTTON_<FLAG> environment variables as
// defaults (COTTON_DATA_DIR for --data-dir).
func ParseFlags(name string, args []string) (Config, error) {
	home, _ := os.UserHomeDir()
	var c Config
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&c.Instance, "instance", env("INSTANCE", "cotton"), "name prefix of every Docker object")
	fs.StringVar(&c.Listen, "listen", env("LISTEN", "127.0.0.1:4566"), "AWS API listen address")
	fs.StringVar(&c.DataDir, "data-dir", env("DATA_DIR", filepath.Join(home, ".cotton")), "state directory")
	fs.StringVar(&c.Region, "region", env("REGION", "us-east-1"), "AWS region")
	fs.StringVar(&c.AccountID, "account-id", env("ACCOUNT_ID", "123456789012"), "AWS account ID")
	fs.StringVar(&c.LogLevel, "log-level", env("LOG_LEVEL", "info"), "debug, info, warn or error")
	fs.IntVar(&c.S3Port, "s3-port", envInt("S3_PORT", 4567), "S3 store port on the Mac")
	fs.IntVar(&c.RegistryPort, "registry-port", envInt("REGISTRY_PORT", 4568), "ECR registry port on the Mac")
	fs.BoolVar(&c.Observability, "observability", env("OBSERVABILITY", "true") == "true", "run the observability stack and database exporters")
	fs.IntVar(&c.GrafanaPort, "grafana-port", envInt("GRAFANA_PORT", 4569), "Grafana port on the Mac")
	fs.IntVar(&c.ConsolePort, "console-port", envInt("CONSOLE_PORT", 4570), "web console port on the Mac (-1: off)")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	return c, nil
}

func envInt(name string, def int) int {
	if v := os.Getenv("COTTON_" + name); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func env(name, def string) string {
	if v := os.Getenv("COTTON_" + name); v != "" {
		return v
	}
	return def
}
