package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/generate"
	awsprovider "github.com/jlvoiseux/cotton_cloud/internal/providers/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/mappers"
	"github.com/jlvoiseux/cotton_cloud/internal/resources"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/server"
	"github.com/jlvoiseux/cotton_cloud/internal/telemetry"
)

const Version = "0.1.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "gen-override" {
		genOverride(os.Args[2:])
		return
	}

	cfg, err := core.ParseConfig(os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	setupLogging(cfg.LogLevel)

	otelShutdown, err := telemetry.Init(context.Background(), cfg.OTelEndpoint)
	if err != nil {
		fmt.Fprintf(os.Stderr, "telemetry init error: %v\n", err)
		os.Exit(1)
	}

	slog.Info("cotton_cloud starting", "version", Version)

	reg := core.NewSchemaRegistry()
	resources.RegisterAll(reg)
	store := core.NewStore(reg)

	rm := runtime.NewRuntimeManager(&cfg)
	rm.CleanupOrphans()
	store.SetRuntime(rm)
	rm.StartStatusLoop(store)

	provider := awsprovider.NewAWSProvider(cfg.AccountID, cfg.Region)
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

	srv := server.New(store, provider, cfg.AWSPort)
	if err := srv.Start(); err != nil {
		slog.Error("failed to start server", "error", err)
		os.Exit(1)
	}

	slog.Info("cotton_cloud ready", "port", cfg.AWSPort)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	slog.Info("shutting down")

	// Graceful shutdown with 30s hard deadline
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

	// 1. Stop HTTP server (5s timeout)
	httpCtx, httpCancel := context.WithTimeout(shutdownCtx, 5*time.Second)
	defer httpCancel()
	srv.Shutdown(httpCtx)

	// 2-5. Shutdown runtime (LB proxies, containers, networks, flush)
	rm.Shutdown(store)

	// 6. OTel shutdown (flush pending telemetry)
	otelShutdown(shutdownCtx)
}

func genOverride(args []string) {
	fs := flag.NewFlagSet("gen-override", flag.ContinueOnError)
	outputDir := fs.String("output-dir", "", "Directory to write provider_override.tf and terraform.tfvars")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	cfg, err := core.ParseConfig(fs.Args())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	if *outputDir == "" {
		fmt.Print(GenerateOverride(cfg.AWSPort))
		return
	}

	overridePath := filepath.Join(*outputDir, "provider_override.tf")
	if err := os.WriteFile(overridePath, []byte(GenerateOverride(cfg.AWSPort)), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "error writing provider_override.tf: %v\n", err)
		os.Exit(1)
	}

	tfvarsPath := filepath.Join(*outputDir, "terraform.tfvars")
	if err := os.WriteFile(tfvarsPath, []byte(GenerateTFVars(cfg.Region)), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "error writing terraform.tfvars: %v\n", err)
		os.Exit(1)
	}
}

func GenerateTFVars(region string) string {
	return generate.TFVars(region)
}

func GenerateOverride(port int) string {
	return generate.Override(port)
}

func setupLogging(level string) {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	telemetry.InstallSlogBridge(lvl)
}
