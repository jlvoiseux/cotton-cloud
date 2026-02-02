package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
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
	cfg, err := core.ParseConfig(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(GenerateOverride(cfg.AWSPort))
}

func GenerateOverride(port int) string {
	endpoint := fmt.Sprintf("http://localhost:%d", port)
	return fmt.Sprintf(`provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = false

  endpoints {
    ec2                    = %q
    ecs                    = %q
    ecr                    = %q
    elasticloadbalancingv2 = %q
    iam                    = %q
    sts                    = %q
    s3                     = %q
    dynamodb               = %q
    cloudwatch             = %q
    cloudwatchlogs         = %q
    sns                    = %q
    codebuild              = %q
    codedeploy             = %q
    codepipeline           = %q
    appautoscaling         = %q
  }

  s3_use_path_style = true
}
`, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint)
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
