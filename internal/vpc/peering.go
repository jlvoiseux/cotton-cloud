package vpc

import (
	"context"
	"fmt"
	"slices"
	"time"

	k3d "github.com/k3d-io/k3d/v5/pkg/types"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// resync is how often a VPC re-attaches regional services (they may have
// been recreated) and an active peering picks up new containers in the
// requester VPC (node groups grow and shrink).
const resync = 30 * time.Second

// PeeringReconciler realizes accepted peerings: see model.KindVPCPeering.
type PeeringReconciler struct {
	Instance string
	Docker   runtime.Docker
	Regional *regional.Set
}

var _ reconcile.Reconciler = (*PeeringReconciler)(nil)

func (r *PeeringReconciler) regionalContainer(name string) bool {
	for _, svc := range r.Regional.Names() {
		if r.Regional.ContainerName(svc) == name {
			return true
		}
	}
	return false
}

// loadBalancer reports a k3d cluster's load balancer, which k3d labels
// with its role: it only fronts the cluster's API on the host.
func loadBalancer(c *runtime.Container) bool {
	return c.Labels[k3d.LabelRole] == string(k3d.LoadBalancerRole)
}

func (r *PeeringReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var spec model.VPCPeeringSpec
	o.DecodeSpec(&spec)
	var status model.VPCPeeringStatus
	o.DecodeStatus(&status)
	if spec.State != "active" {
		// Pending: nothing attached yet.
		return reconcile.Outcome{Status: status}, nil
	}
	from := model.VPCNetworkName(r.Instance, spec.RequesterVPC)
	to := model.VPCNetworkName(r.Instance, spec.AccepterVPC)
	members, err := r.Docker.NetworkContainers(ctx, from)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	present, err := r.Docker.NetworkContainers(ctx, to)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	var attached []string
	// On failure, keep every container this pass may have attached, so
	// Finalize detaches it.
	partial := func(err error) (reconcile.Outcome, error) {
		all := slices.Clone(status.Attached)
		for _, c := range attached {
			if !slices.Contains(all, c) {
				all = append(all, c)
			}
		}
		return reconcile.Outcome{Status: model.VPCPeeringStatus{Attached: all}}, err
	}
	for _, c := range members {
		if r.regionalContainer(c) {
			continue
		}
		if slices.Contains(present, c) && !slices.Contains(status.Attached, c) {
			continue // a member of both VPCs on its own
		}
		info, err := r.Docker.InspectContainer(ctx, c)
		if err != nil {
			return partial(err)
		}
		if info == nil || loadBalancer(info) {
			continue // gone since the listing, or not a workload
		}
		// The container keeps its DNS names (a database's endpoint, say)
		// on the accepter network.
		if err := r.Docker.Connect(ctx, to, c, info.Aliases[from]); err != nil {
			return partial(fmt.Errorf("attach %s to %s: %w", c, spec.AccepterVPC, err))
		}
		attached = append(attached, c)
	}
	// Containers that left the requester VPC are detached.
	for _, c := range status.Attached {
		if !slices.Contains(attached, c) {
			if err := r.Docker.Disconnect(ctx, to, c); err != nil {
				return partial(err)
			}
		}
	}
	return reconcile.Outcome{Status: model.VPCPeeringStatus{Attached: attached}, RequeueAfter: resync}, nil
}

// Finalize detaches what the peering attached.
func (r *PeeringReconciler) Finalize(ctx context.Context, o *store.Object) error {
	var spec model.VPCPeeringSpec
	o.DecodeSpec(&spec)
	var status model.VPCPeeringStatus
	o.DecodeStatus(&status)
	to := model.VPCNetworkName(r.Instance, spec.AccepterVPC)
	for _, c := range status.Attached {
		if err := r.Docker.Disconnect(ctx, to, c); err != nil {
			return err
		}
	}
	return nil
}
