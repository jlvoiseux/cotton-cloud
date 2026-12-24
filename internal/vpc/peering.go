package vpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"

	k3d "github.com/k3d-io/k3d/v5/pkg/types"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// PeeringReconciler realizes accepted peerings: see model.KindVPCPeering.
// The resync picks up new nodes in the requester VPC (node groups grow and
// shrink) and restores the guard of nodes that restarted.
type PeeringReconciler struct {
	Instance string
	Docker   runtime.Docker
	// Isolation opens the accepter's network to the nodes attached to it
	// and closes it again; nil when nothing closes it.
	Isolation *Isolation
}

var _ reconcile.Reconciler = (*PeeringReconciler)(nil)

// clusterNode reports a server or agent of a k3d cluster on network, by
// k3d's labels: the only containers a peering attaches. Nodes that another
// peering attached there belong to another network; a cluster's load
// balancer only fronts its API on the host; databases and the like are
// reached from, not reach.
func clusterNode(c *runtime.Container, network string) bool {
	role := c.Labels[k3d.LabelRole]
	return c.Labels[k3d.LabelNetwork] == network && (role == string(k3d.ServerRole) || role == string(k3d.AgentRole))
}

// iptables is k3s's own, in its node image.
const iptables = "/bin/aux/iptables"

// guard makes an attached node drop connections opened from the
// accepter's network (on the interface holding the node's address there),
// so the peering is one-way: replies to the node's own connections pass,
// and so do connections from peers, the requester's other attached nodes
// (Docker's DNS may answer a node's name with its address on either
// network). The rules live in a chain of their own, refilled on each pass
// as node groups grow and shrink. With peers nil, the chain is removed,
// before the node is detached.
func (r *PeeringReconciler) guard(ctx context.Context, container, network string, peers []string) error {
	add := peers != nil
	info, err := r.Docker.InspectContainer(ctx, container)
	if err != nil || info == nil || !info.Running {
		return err // gone or stopped: a restart re-runs the guard
	}
	ip := net.ParseIP(info.Networks[network])
	if ip == nil {
		if add {
			return fmt.Errorf("guard %s: no address on %s", container, network)
		}
		return nil
	}
	ipt := iptables + " -t mangle "
	script := "set -- $(ip -o -4 addr show to " + ip.String() + `); [ -n "$2" ] || exit 3; c="COTTON-PEER-$2"; `
	jump := `PREROUTING -i "$2" -j "$c"`
	if add {
		script += ipt + `-N "$c" 2>/dev/null; ` + ipt + `-F "$c" || exit 4; `
		for _, p := range peers {
			script += ipt + `-A "$c" -s ` + p + ` -j RETURN && `
		}
		script += ipt + `-A "$c" -m conntrack --ctstate NEW -j DROP && { ` +
			ipt + "-C " + jump + " 2>/dev/null || " + ipt + "-I " + jump + "; }"
	} else {
		script += "while " + ipt + "-D " + jump + ` 2>/dev/null; do :; done; ` + ipt + `-F "$c" 2>/dev/null; ` + ipt + `-X "$c" 2>/dev/null; true`
	}
	code, out, err := r.Docker.Exec(ctx, container, []string{"sh", "-c", script})
	switch {
	case !add:
		return nil // best effort: the interface goes with the detach
	case err != nil:
		return fmt.Errorf("guard %s: %w", container, err)
	case code != 0:
		return fmt.Errorf("guard %s (%d): %s", container, code, out)
	}
	return nil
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
		info, err := r.Docker.InspectContainer(ctx, c)
		if err != nil {
			return partial(err)
		}
		if info == nil || !clusterNode(info, from) {
			continue // gone since the listing, or not a cluster node
		}
		if err := r.Docker.Connect(ctx, to, c, nil); err != nil {
			return partial(fmt.Errorf("attach %s to %s: %w", c, spec.AccepterVPC, err))
		}
		attached = append(attached, c)
	}
	// Every attached node's address on the accepter network: the peers
	// each node's guard lets in.
	peers := []string{}
	for _, c := range attached {
		info, err := r.Docker.InspectContainer(ctx, c)
		if err != nil {
			return partial(err)
		}
		if info == nil {
			continue
		}
		if ip := net.ParseIP(info.Networks[to]); ip != nil {
			peers = append(peers, ip.String())
		}
	}
	// Every node is guarded, even if another's guard fails.
	var guards []error
	for _, c := range attached {
		guards = append(guards, r.guard(ctx, c, to, peers))
	}
	if err := errors.Join(guards...); err != nil {
		return partial(err)
	}
	if err := r.Isolation.isolate(ctx, attached); err != nil {
		return partial(err)
	}
	// Containers that left the requester VPC, or are no longer attached
	// (databases, before peering attached nodes only), are detached.
	for _, c := range status.Attached {
		if !slices.Contains(attached, c) {
			if err := r.detach(ctx, to, c); err != nil {
				return partial(err)
			}
		}
	}
	return reconcile.Outcome{Status: model.VPCPeeringStatus{Attached: attached}}, nil
}

// Finalize detaches what the peering attached.
func (r *PeeringReconciler) Finalize(ctx context.Context, o *store.Object) error {
	var spec model.VPCPeeringSpec
	o.DecodeSpec(&spec)
	var status model.VPCPeeringStatus
	o.DecodeStatus(&status)
	to := model.VPCNetworkName(r.Instance, spec.AccepterVPC)
	for _, c := range status.Attached {
		if err := r.detach(ctx, to, c); err != nil {
			return err
		}
	}
	return nil
}

// detach removes a node's guard, then the node from the accepter's
// network.
func (r *PeeringReconciler) detach(ctx context.Context, network, container string) error {
	if err := r.guard(ctx, container, network, nil); err != nil {
		return err
	}
	if err := r.Docker.Disconnect(ctx, network, container); err != nil {
		return err
	}
	return r.Isolation.isolate(ctx, []string{container})
}
