package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
)

// Reset removes every cluster and container of the instance, for when state and runtime
// have drifted beyond repair or for a clean slate. With purge it also
// removes the data volumes, the networks and the state database. It is
// refused while Cotton Cloud runs on the same data directory.
func Reset(ctx context.Context, cfg Config, purge bool) error {
	unlock, err := lockDataDir(cfg.DataDir)
	if err != nil {
		return err
	}
	defer unlock()
	docker, err := runtime.NewDocker()
	if err != nil {
		return err
	}
	// Clusters first: k3d removes their nodes, volumes and helpers.
	clusters, err := runtime.NewClusters(docker)
	if err != nil {
		return err
	}
	clusterNames, err := clusters.List(ctx, map[string]string{runtime.LabelInstance: cfg.Instance})
	if err != nil {
		return err
	}
	leftovers, err := clusters.Leftovers(ctx, cfg.Instance+"-")
	if err != nil {
		return err
	}
	clusterNames = append(clusterNames, leftovers...)
	for _, c := range clusterNames {
		if err := clusters.Delete(ctx, c); err != nil {
			return fmt.Errorf("delete cluster %s: %w", c, err)
		}
	}
	names, err := docker.ListManaged(ctx, map[string]string{runtime.LabelInstance: cfg.Instance})
	if err != nil {
		return err
	}
	for _, n := range names {
		if err := docker.RemoveContainer(ctx, n); err != nil {
			return fmt.Errorf("remove %s: %w", n, err)
		}
	}
	if !purge {
		return nil
	}
	// Every volume is named after the instance: regional services' and
	// databases'.
	volumes, err := docker.ListVolumes(ctx, cfg.Instance+"-")
	if err != nil {
		return err
	}
	for _, v := range volumes {
		if err := docker.RemoveVolume(ctx, v); err != nil {
			return fmt.Errorf("remove volume %s: %w", v, err)
		}
	}
	networks, err := docker.ListNetworks(ctx, map[string]string{runtime.LabelInstance: cfg.Instance})
	if err != nil {
		return err
	}
	for _, n := range networks {
		if err := docker.RemoveNetwork(ctx, n); err != nil {
			return fmt.Errorf("remove network %s: %w", n, err)
		}
	}
	db := filepath.Join(cfg.DataDir, "state.db")
	for _, f := range []string{db, db + "-wal", db + "-shm"} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	slog.Info("purged", "instance", cfg.Instance)
	return nil
}
