package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/autoscaler"
	"github.com/jlvoiseux/cotton-cloud/internal/eks"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// runAutoscalerSync runs the cluster autoscaler in every cluster with an
// autoscaled node group, and serves its provider.
func (a *App) runAutoscalerSync(ctx context.Context) {
	for {
		a.syncAutoscalers(ctx)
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

// deployed identifies objects applied to a cluster: another version of
// Cotton Cloud applies others, and a cluster created again (it has a new
// CA) holds none.
func deployed(cluster *store.Object, objs []any) string {
	var st model.EKSClusterStatus
	cluster.DecodeStatus(&st)
	b, _ := json.Marshal(objs)
	sum := sha256.Sum256(append(b, st.CAData...))
	return hex.EncodeToString(sum[:8])
}

// syncAutoscalers deploys the autoscaler where it is wanted and removes it
// where it was deployed and is not wanted any more. What was deployed is
// read from the store, so a change made while Cotton Cloud was down is
// caught up with.
func (a *App) syncAutoscalers(ctx context.Context) {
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
		applied, known := a.Autoscalers.Applied(c.ID)
		if c.Phase != store.PhaseActive || (!want[c.ID] && !known) {
			continue
		}
		kube, err := a.Clusters.Kube(ctx, model.K3dClusterName(a.Config.Instance, c.ID))
		if err != nil {
			continue
		}
		if !want[c.ID] {
			if err := eks.RemoveObjects(ctx, kube, autoscaler.Objects("", 0)); err != nil {
				slog.Warn("remove cluster autoscaler", "cluster", c.ID, "error", err)
				continue
			}
			a.Autoscalers.Stop(c.ID)
			continue
		}
		port, err := a.Autoscalers.Ensure(c.ID)
		if err != nil {
			slog.Error("autoscaler provider", "cluster", c.ID, "error", err)
			continue
		}
		objs := autoscaler.Objects("host.k3d.internal", port)
		hash := deployed(c, objs)
		if applied == hash {
			continue
		}
		if err := eks.ApplyObjects(ctx, kube, objs); err != nil {
			slog.Warn("apply cluster autoscaler", "cluster", c.ID, "error", err)
			continue
		}
		if err := a.Autoscalers.SetApplied(c.ID, hash); err != nil {
			slog.Warn("record cluster autoscaler", "cluster", c.ID, "error", err)
			continue
		}
		slog.Info("cluster autoscaler deployed", "cluster", c.ID, "provider-port", port)
	}
	// Deleted clusters: stop serving them.
	a.Autoscalers.Prune(func(c string) bool { return live[c] })
}
