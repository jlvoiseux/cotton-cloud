package app

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	Listen    string // AWS API address
	DataDir   string // state.db and generated files
	Region    string
	AccountID string
	LogLevel  string
}

// ParseFlags reads flags, with COTTON_<FLAG> environment variables as
// defaults (COTTON_DATA_DIR for --data-dir).
func ParseFlags(name string, args []string) (Config, error) {
	home, _ := os.UserHomeDir()
	var c Config
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&c.Listen, "listen", env("LISTEN", "127.0.0.1:4566"), "AWS API listen address")
	fs.StringVar(&c.DataDir, "data-dir", env("DATA_DIR", filepath.Join(home, ".cotton")), "state directory")
	fs.StringVar(&c.Region, "region", env("REGION", "us-east-1"), "AWS region")
	fs.StringVar(&c.AccountID, "account-id", env("ACCOUNT_ID", "123456789012"), "AWS account ID")
	fs.StringVar(&c.LogLevel, "log-level", env("LOG_LEVEL", "info"), "debug, info, warn or error")
	if err := fs.Parse(args); err != nil {
		return c, err
	}
	if fs.NArg() > 0 {
		return c, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	return c, nil
}

func env(name, def string) string {
	if v := os.Getenv("COTTON_" + name); v != "" {
		return v
	}
	return def
}
