package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/regional"
	"github.com/jlvoiseux/cotton_cloud/internal/retention"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/s3proxy"
)

// retentionInterval is how often lifecycle policies are applied. ECR
// evaluates its policies within a day and S3 once a day; ten minutes
// keeps the farm's disk in check without waiting.
const retentionInterval = 10 * time.Minute

func (a *App) runRetention(ctx context.Context) {
	ecrRunner := &retention.ECR{Store: a.Store, Registry: a.registry, GC: a.registryGC}
	s3Runner := &retention.S3{Configs: s3proxy.Configs{Store: a.Store}, Client: func() (retention.S3API, bool) {
		c, ok := a.s3Client()
		return c, ok
	}}
	for {
		if _, ok := regional.Endpoint(a.Store, "ecr"); ok {
			if deleted, err := ecrRunner.Run(ctx); err != nil {
				slog.Error("ecr lifecycle", "error", err)
			} else if len(deleted) > 0 {
				slog.Info("ecr lifecycle expired images", "repositories", len(deleted))
			}
		}
		if res, err := s3Runner.Run(ctx); err != nil {
			slog.Error("s3 lifecycle", "error", err)
		} else if len(res.Expired)+len(res.Aborted) > 0 {
			slog.Info("s3 lifecycle", "expired", res.Expired, "aborted", res.Aborted)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retentionInterval):
		}
	}
}

// registryGC frees the blobs of deleted images: the registry's garbage
// collector must not run beside a serving registry, so the registry stops
// for the few seconds it takes. Pushes in that window fail and are
// retried by the clients.
func (a *App) registryGC(ctx context.Context) error {
	name := a.Regional.ContainerName("ecr")
	svc := a.Regional.Services["ecr"]
	// The regional reconciler would start the registry again mid-way.
	defer a.Regional.Pause("ecr")()
	if err := a.Docker.StopContainer(ctx, name); err != nil {
		return fmt.Errorf("stop registry: %w", err)
	}
	code, out, err := a.Docker.RunOnce(ctx, runtime.ContainerSpec{
		Name:   name + "-gc",
		Image:  svc.Image,
		Cmd:    []string{"garbage-collect", "/etc/docker/registry/config.yml"},
		Env:    []string{"REGISTRY_STORAGE_DELETE_ENABLED=true"},
		Mounts: svc.Mounts,
		Labels: map[string]string{"cotton.cloud/instance": a.Config.Instance},
	})
	// Started again even if ctx is cancelled (Cotton Cloud stopping).
	startErr := a.Docker.StartContainer(context.WithoutCancel(ctx), name)
	if err != nil {
		return fmt.Errorf("garbage-collect: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("garbage-collect exited %d: %s", code, out)
	}
	if startErr != nil {
		return fmt.Errorf("restart registry: %w", startErr)
	}
	return nil
}
