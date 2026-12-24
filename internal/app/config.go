package app

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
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
	// Observability runs the monitoring stack (Prometheus, Loki,
	// Alertmanager, Grafana) and database exporters.
	Observability bool
	GrafanaPort   int // Grafana on the Mac (0 picks a free port)
	// ConsolePort is the web console on the Mac (0 picks a free port, -1
	// turns it off).
	ConsolePort int
	// MemoryScale is the share of an instance type's or class's AWS
	// memory its container gets.
	MemoryScale float64
	// VolumesDir holds the Mac folders behind the st1 volume class.
	VolumesDir string
	// SeedDir holds the files cotton.cloud/seed tags may name.
	SeedDir string
	// ServerMemory caps each cluster's control plane node.
	ServerMemory string
	// MinVMMemory and MinVMDisk are what the Docker VM should have; less is
	// reported at startup and on the Usage page.
	MinVMMemory int64
	MinVMDisk   int64
	// WebhookPort serves Kubernetes admission webhooks over TLS (0 picks
	// a free port).
	WebhookPort int
	// HeadlampPort serves Headlamp, the Kubernetes web UI, on the Mac
	// (0 picks a free port, -1 turns it off).
	HeadlampPort int
	// DNSPort serves the Route 53 zones on the Mac's loopback, UDP and
	// TCP (0 picks a free port).
	DNSPort int
	// Mirror runs pull-through caches of the public registries for the
	// clusters' nodes.
	Mirror bool
}

// ParseFlags reads flags, with COTTON_<FLAG> environment variables as
// defaults (COTTON_DATA_DIR for --data-dir).
func ParseFlags(name string, args []string) (Config, error) {
	home, _ := os.UserHomeDir()
	var c Config
	var envErrs []error
	envInt := func(name string, def int) int {
		v := os.Getenv("COTTON_" + name)
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			envErrs = append(envErrs, fmt.Errorf("COTTON_%s=%q: not a whole number", name, v))
		}
		return n
	}
	envFloat := func(name string, def float64) float64 {
		v := os.Getenv("COTTON_" + name)
		if v == "" {
			return def
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			envErrs = append(envErrs, fmt.Errorf("COTTON_%s=%q: not a number", name, v))
		}
		return f
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&c.Instance, "instance", env("INSTANCE", "cotton"), "name prefix of every Docker object")
	fs.StringVar(&c.Listen, "listen", env("LISTEN", "127.0.0.1:4566"), "AWS-compatible API listen address (loopback only)")
	fs.StringVar(&c.DataDir, "data-dir", env("DATA_DIR", filepath.Join(home, ".cotton")), "state directory")
	fs.StringVar(&c.Region, "region", env("REGION", "us-east-1"), "AWS region")
	fs.StringVar(&c.AccountID, "account-id", env("ACCOUNT_ID", "123456789012"), "AWS account ID")
	fs.StringVar(&c.LogLevel, "log-level", env("LOG_LEVEL", "info"), "debug, info, warn or error")
	fs.IntVar(&c.S3Port, "s3-port", envInt("S3_PORT", 4567), "S3 store port on the Mac")
	fs.IntVar(&c.RegistryPort, "registry-port", envInt("REGISTRY_PORT", 4568), "ECR registry port on the Mac")
	fs.BoolVar(&c.Observability, "observability", env("OBSERVABILITY", "true") == "true", "run the observability stack and database exporters")
	fs.IntVar(&c.GrafanaPort, "grafana-port", envInt("GRAFANA_PORT", 4569), "Grafana port on the Mac")
	fs.IntVar(&c.ConsolePort, "console-port", envInt("CONSOLE_PORT", 4570), "web console port on the Mac (-1: off)")
	fs.Float64Var(&c.MemoryScale, "memory-scale", envFloat("MEMORY_SCALE", 0.5), "share of an instance's AWS memory its container gets")
	fs.StringVar(&c.SeedDir, "seed-dir", env("SEED_DIR", ""), "folder of the files cotton.cloud/seed tags may name (default DATA_DIR/seeds)")
	fs.StringVar(&c.VolumesDir, "volumes-dir", env("VOLUMES_DIR", ""), "Mac folder behind the st1 volume class (default DATA_DIR/volumes)")
	fs.StringVar(&c.ServerMemory, "server-memory", env("SERVER_MEMORY", "2g"), "memory cap of each cluster's control plane node")
	fs.IntVar(&c.DNSPort, "dns-port", envInt("DNS_PORT", 4572), "DNS port on the Mac for the Route 53 zones (UDP and TCP)")
	fs.IntVar(&c.WebhookPort, "webhook-port", envInt("WEBHOOK_PORT", 4571), "admission webhook (TLS) port on the Mac")
	fs.IntVar(&c.HeadlampPort, "headlamp-port", envInt("HEADLAMP_PORT", 4573), "Headlamp (Kubernetes web UI) port on the Mac (-1: off)")
	fs.BoolVar(&c.Mirror, "mirror", env("MIRROR", "true") == "true", "cache public images pulled by cluster nodes")
	minMem := fs.String("min-vm-memory", env("MIN_VM_MEMORY", "32Gi"), "Docker VM memory below which a warning is shown")
	minDisk := fs.String("min-vm-disk", env("MIN_VM_DISK", "300Gi"), "Docker VM disk below which a warning is shown")
	if err := errors.Join(envErrs...); err != nil {
		return c, err
	}
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	var err error
	if c.MinVMMemory, err = model.ParseBytes(*minMem); err != nil {
		return c, fmt.Errorf("-min-vm-memory: %w", err)
	}
	if c.MinVMDisk, err = model.ParseBytes(*minDisk); err != nil {
		return c, fmt.Errorf("-min-vm-disk: %w", err)
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if !instanceName.MatchString(c.Instance) {
		return c, fmt.Errorf("-instance %q: only a-z and 0-9", c.Instance)
	}
	if c.SeedDir == "" {
		c.SeedDir = filepath.Join(c.DataDir, "seeds")
	}
	if c.VolumesDir == "" {
		c.VolumesDir = filepath.Join(c.DataDir, "volumes")
	}
	if err := loopback(c.Listen); err != nil {
		return c, fmt.Errorf("-listen: %w", err)
	}
	return c, nil
}

// instanceName has no dash: everything an instance owns is named
// "<instance>-...", and a reset of "cotton" would take "cotton-2-..." for
// its own.
var instanceName = regexp.MustCompile(`^[a-z0-9]+$`)

// loopback refuses an address other machines could reach: the API has no
// authentication (see Security in the README).
func loopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("%s is not a loopback address: Cotton Cloud has no authentication", addr)
	}
	return nil
}

func env(name, def string) string {
	if v := os.Getenv("COTTON_" + name); v != "" {
		return v
	}
	return def
}
