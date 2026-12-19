// Command cotton is Cotton Cloud: a local AWS for EKS clusters and the managed
// services around them, driven by OpenTofu through its AWS-compatible API.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
)

const version = "0.2.0-dev"

const usage = `usage: cotton <command> [flags]

commands:
  serve       run the AWS-compatible API, the console and the reconcilers (default)
  endpoints   list where the API and the services are, from the Mac and from VPCs
  env         print AWS_* exports for a shell: eval "$(cotton env)"
  stop ENV    stop an environment's clusters and databases, keeping their state
  start ENV   start a stopped environment again
  envs        list environments, whether they are stopped, and their bring-up time
  usage       show the budget lines against their targets, and orphaned storage
  backup DIR  snapshot every database and copy them and every bucket to DIR
  restore DIR put a backup's objects back and import its snapshots
  resolver    print the commands that send macOS's queries for the private
              Route 53 zones to Cotton Cloud: cotton resolver | sudo sh
              (cotton resolver remove | sudo sh undoes it)
  budget LINE SIZE
              set a budget line's target (cotton budget volumes 150Gi)
  reset       remove the instance's containers (-purge: also volumes, networks, state)
  version     print the version

Run "cotton <command> -h" for the flags of a command.
`

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve(args)
	case "endpoints":
		err = endpoints(args)
	case "stop", "start":
		err = setEnvironment(cmd, args)
	case "envs":
		err = listEnvironments(args)
	case "env":
		err = env(args)
	case "backup":
		err = backup(args)
	case "restore":
		err = restore(args)
	case "usage":
		err = showUsage(args)
	case "resolver":
		err = resolver(args)
	case "budget":
		err = setBudget(args)
	case "reset":
		err = reset(args)
	case "version":
		fmt.Println(version)
	case "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "cotton %s: %v\n", cmd, err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	cfg, err := app.ParseFlags("serve", args)
	if err != nil {
		return err
	}
	setupLogging(cfg.LogLevel)
	slog.Info("cotton cloud starting", "version", version)

	a, err := app.New(cfg)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return a.Run(ctx)
}

func setupLogging(level string) {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(level)); err != nil {
		lvl = slog.LevelInfo
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lvl})))
}

func reset(args []string) error {
	purge := false
	var rest []string
	for _, a := range args {
		if a == "-purge" || a == "--purge" {
			purge = true
			continue
		}
		rest = append(rest, a)
	}
	cfg, err := app.ParseFlags("reset", rest)
	if err != nil {
		return err
	}
	setupLogging(cfg.LogLevel)
	return app.Reset(context.Background(), cfg, purge)
}
