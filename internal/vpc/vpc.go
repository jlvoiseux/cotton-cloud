// Package vpc realizes VPCs as Docker networks.
//
// Clusters and databases in a VPC are attached to its network and reach each
// other by name; Docker keeps networks apart, so other VPCs cannot. Every
// regional service (S3, the registry, observability) is attached to every
// VPC network under its stable hostname.
package vpc

import (
	"context"
	"fmt"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

type Reconciler struct {
	Instance string
	Docker   runtime.Docker
	Regional *regional.Set
}

var _ reconcile.Reconciler = (*Reconciler)(nil)

func (r *Reconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	network := model.VPCNetworkName(r.Instance, o.ID)
	if err := r.Docker.EnsureNetwork(ctx, network, runtime.ManagedLabels(r.Instance, model.KindVPC, o.ID)); err != nil {
		return reconcile.Outcome{}, fmt.Errorf("network: %w", err)
	}
	status := model.VPCStatus{Network: network}
	pending := false
	for _, name := range r.Regional.Names() {
		ctr := r.Regional.ContainerName(name)
		c, err := r.Docker.InspectContainer(ctx, ctr)
		if err != nil {
			return reconcile.Outcome{}, err
		}
		if c == nil {
			pending = true
			continue
		}
		if _, attached := c.Networks[network]; attached {
			continue
		}
		if err := r.Docker.Connect(ctx, network, ctr, []string{r.Regional.Services[name].Hostname}); err != nil {
			return reconcile.Outcome{}, fmt.Errorf("attach %s: %w", name, err)
		}
	}
	// Come back to attach the stragglers soon, and otherwise now and then:
	// a regional service that is recreated leaves every VPC network.
	out := reconcile.Outcome{Status: status, RequeueAfter: resync}
	if pending {
		out.RequeueAfter = reconcile.DefaultPoll
	}
	return out, nil
}

// Finalize detaches the regional services and removes the network. It
// fails, and is retried, while a cluster or database is still attached.
func (r *Reconciler) Finalize(ctx context.Context, o *store.Object) error {
	network := model.VPCNetworkName(r.Instance, o.ID)
	for _, name := range r.Regional.Names() {
		if err := r.Docker.Disconnect(ctx, network, r.Regional.ContainerName(name)); err != nil {
			return err
		}
	}
	return r.Docker.RemoveNetwork(ctx, network)
}
