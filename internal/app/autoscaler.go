package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/autoscaler"
	"github.com/jlvoiseux/cotton_cloud/internal/eks"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// runAutoscalerSync runs the cluster autoscaler in every cluster with an
// autoscaled node group, and serves its provider.
func (a *App) runAutoscalerSync(ctx context.Context) {
	applied := map[string]int{} // cluster -> port last applied
	for {
		a.syncAutoscalers(ctx, applied)
		select {
		case <-ctx.Done():
			a.Autoscalers.Shutdown()
			return
		case <-time.After(15 * time.Second):
		}
	}
}

// autoscaledClusters lists the clusters with an autoscaled node group.
func autoscaledClusters(st *store.Store) map[string]bool {
	out := map[string]bool{}
	groups, _ := st.List(model.KindEKSNodegroup)
	for _, g := range groups {
		if !g.Deleting && autoscaler.Enabled(g.Tags) {
			out[g.Parent] = true
		}
	}
	return out
}

func (a *App) syncAutoscalers(ctx context.Context, applied map[string]int) {
	want := autoscaledClusters(a.Store)
	clusters, err := a.Store.List(model.KindEKSCluster)
	if err != nil {
		return
	}
	live := map[string]bool{}
	for _, c := range clusters {
		if c.Deleting {
			continue
		}
		live[c.ID] = true
		if c.Phase != store.PhaseActive {
			continue
		}
		kube, err := a.Clusters.Kube(ctx, model.K3dClusterName(a.Config.Instance, c.ID))
		if err != nil {
			continue
		}
		if !want[c.ID] {
			if a.Autoscalers.Serving(c.ID) || applied[c.ID] != 0 {
				if err := eks.RemoveObjects(ctx, kube, autoscaler.Objects("", 0)); err != nil {
					slog.Warn("remove cluster autoscaler", "cluster", c.ID, "error", err)
					continue
				}
				a.Autoscalers.Stop(c.ID)
				delete(applied, c.ID)
			}
			continue
		}
		port, err := a.Autoscalers.Ensure(c.ID)
		if err != nil {
			slog.Error("autoscaler provider", "cluster", c.ID, "error", err)
			continue
		}
		if applied[c.ID] == port {
			continue
		}
		if err := eks.ApplyObjects(ctx, kube, autoscaler.Objects("host.k3d.internal", port)); err != nil {
			slog.Warn("apply cluster autoscaler", "cluster", c.ID, "error", err)
			continue
		}
		applied[c.ID] = port
		slog.Info("cluster autoscaler deployed", "cluster", c.ID, "provider-port", port)
	}
	// Deleted clusters: stop serving them.
	for c := range applied {
		if !live[c] {
			a.Autoscalers.Stop(c)
			delete(applied, c)
		}
	}
}
