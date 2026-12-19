package vpc

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// PeeringResync is how often an active peering picks up new containers
// in the requester VPC (node groups grow and shrink).
const PeeringResync = 30 * time.Second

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

func (r *PeeringReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var spec model.VPCPeeringSpec
	o.DecodeSpec(&spec)
	var status model.VPCPeeringStatus
	o.DecodeStatus(&status)
	if spec.State != "active" {
		// Pending or rejected: nothing attached (a rejected peering that
		// was active never is: rejection only applies when pending).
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
	for _, c := range members {
		if r.regionalContainer(c) || strings.HasSuffix(c, "-serverlb") {
			continue
		}
		if slices.Contains(present, c) && !slices.Contains(status.Attached, c) {
			continue // a member of both VPCs on its own
		}
		// The container keeps its DNS names (a database's endpoint, say)
		// on the accepter network.
		info, err := r.Docker.InspectContainer(ctx, c)
		if err != nil {
			return reconcile.Outcome{Status: status}, err
		}
		if info == nil {
			continue // gone since the listing
		}
		aliases := info.Aliases[from]
		if _, on := info.Networks[to]; on && !containsAll(info.Aliases[to], aliases) {
			// Attached without them (by an earlier version): attach again.
			if err := r.Docker.Disconnect(ctx, to, c); err != nil {
				return reconcile.Outcome{Status: status}, err
			}
		}
		if err := r.Docker.Connect(ctx, to, c, aliases); err != nil {
			return reconcile.Outcome{Status: status}, fmt.Errorf("attach %s to %s: %w", c, spec.AccepterVPC, err)
		}
		attached = append(attached, c)
	}
	// Containers that left the requester VPC are detached.
	for _, c := range status.Attached {
		if !slices.Contains(attached, c) {
			if err := r.Docker.Disconnect(ctx, to, c); err != nil {
				return reconcile.Outcome{Status: status}, err
			}
		}
	}
	return reconcile.Outcome{Status: model.VPCPeeringStatus{Attached: attached}, RequeueAfter: PeeringResync}, nil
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

func containsAll(have, want []string) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}
	return true
}
