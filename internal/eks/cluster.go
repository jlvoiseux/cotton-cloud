// Package eks realizes EKS clusters and node groups with k3d.
package eks

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/environments"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

const webhookConfigPath = "/etc/cotton/eks-webhook.yaml"

// ClusterReconciler turns an EKS cluster into a k3s cluster on its VPC's
// network. The server node is tainted so only node groups run pods, as on
// EKS, and its API server authenticates EKS tokens through Cotton Cloud.
type ClusterReconciler struct {
	Instance string
	Store    *store.Store
	Clusters runtime.Clusters
	// WebhookURL is the token webhook as seen from a cluster node.
	WebhookURL string
	// Registries returns the k3s registries.yaml every cluster is created
	// with, or false while the registry it names is not up.
	Registries func() (string, bool)
	// Docker removes a deleted cluster's gp3 volume.
	Docker runtime.Docker
	// VolumesDir holds the Mac folders backing the st1 class.
	VolumesDir string
	// ServerMemory caps the control plane node ("2g").
	ServerMemory string
}

var _ reconcile.Reconciler = (*ClusterReconciler)(nil)

func (r *ClusterReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var spec model.EKSClusterSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return reconcile.Outcome{}, err
	}
	if environments.Stopped(r.Store, o.Tags) {
		if out, stopped, err := r.stop(ctx, o); stopped || err != nil {
			return out, err
		}
		// Not created yet: create it, so the API can report an endpoint;
		// the next pass stops it.
	}
	vpc, err := r.Store.Get(model.KindVPC, spec.VPCID)
	if err != nil {
		return reconcile.Outcome{}, fmt.Errorf("VPC %s: %w", spec.VPCID, err)
	}
	if vpc.Phase != store.PhaseActive {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	name := model.K3dClusterName(r.Instance, o.ID)
	info, err := r.Clusters.Get(ctx, name)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	var status model.EKSClusterStatus
	o.DecodeStatus(&status)
	if info != nil && (info.Incomplete || status.K3dCluster == "") {
		// An interrupted create (Cotton Cloud killed, Docker restarted):
		// start over. One with its server node but never recorded may lack
		// what a create does last.
		slog.Warn("removing incomplete k3d cluster", "cluster", name)
		if err := r.Clusters.Delete(ctx, name); err != nil {
			return reconcile.Outcome{}, fmt.Errorf("remove incomplete cluster %s: %w", name, err)
		}
		info = nil
	}
	if info != nil && info.Outdated {
		if err := r.Clusters.Upgrade(ctx, name, model.ClusterHostname(o.ID)); err != nil {
			return reconcile.Outcome{}, err
		}
		info.Running = false
	}
	if info == nil {
		var registries string
		if r.Registries != nil {
			var ok bool
			if registries, ok = r.Registries(); !ok {
				return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
			}
		}
		if err := r.create(ctx, o.ID, name, spec, registries); err != nil {
			return reconcile.Outcome{}, err
		}
	} else if !info.Running {
		if err := r.Clusters.Start(ctx, name); err != nil {
			return reconcile.Outcome{}, fmt.Errorf("start %s: %w", name, err)
		}
	}
	status.K3dCluster = name // from here on it is whole
	if info == nil || !info.Running {
		if info, err = r.Clusters.Get(ctx, name); err != nil {
			return reconcile.Outcome{Status: status}, err
		}
	}
	if info == nil || !info.Running || info.Endpoint == "" {
		return reconcile.Outcome{Phase: store.PhasePending, Status: status, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	status.Endpoint, status.CAData = info.Endpoint, base64.StdEncoding.EncodeToString(info.CAData)
	return reconcile.Outcome{Status: status}, nil
}

func (r *ClusterReconciler) create(ctx context.Context, cluster, name string, spec model.EKSClusterSpec, registries string) error {
	if r.VolumesDir != "" {
		if err := os.MkdirAll(model.ST1Dir(r.VolumesDir, r.Instance, cluster), 0o755); err != nil {
			return fmt.Errorf("st1 folder: %w", err)
		}
	}
	image, err := model.K3sImage(spec.Version)
	if err != nil {
		return err
	}
	var args []string
	for _, c := range append(append([]string{}, model.DefaultDisabled...), spec.Disable...) {
		if c == "network-policy" {
			args = append(args, "--disable-network-policy")
			continue
		}
		args = append(args, "--disable="+c)
	}
	if !spec.SingleNode {
		// The control plane runs no workloads; node groups do.
		args = append(args, "--node-taint=node-role.kubernetes.io/control-plane:NoSchedule")
	}
	args = append(args,
		"--kube-apiserver-arg=authentication-token-webhook-config-file="+webhookConfigPath,
		"--kube-apiserver-arg=authentication-token-webhook-version=v1",
		// Reachable by name from its VPC and peered ones.
		"--tls-san="+model.ClusterHostname(cluster),
		"--tls-san="+model.K3dServerName(r.Instance, cluster),
	)
	cs := runtime.ClusterSpec{
		Name:         name,
		Image:        image,
		Network:      model.VPCNetworkName(r.Instance, spec.VPCID),
		Hostname:     model.ClusterHostname(cluster),
		Labels:       runtime.ManagedLabels(r.Instance, model.KindEKSCluster, strings.TrimPrefix(name, r.Instance+"-")),
		ServerArgs:   args,
		Files:        []runtime.File{{Path: webhookConfigPath, Content: webhookKubeconfig(r.WebhookURL)}},
		Registries:   registries,
		Volumes:      model.NodeVolumes(r.Instance, cluster, r.VolumesDir),
		APIPort:      spec.APIPort,
		ServerMemory: r.ServerMemory,
	}
	return r.Clusters.Create(ctx, cs)
}

// Finalize deletes the k3d cluster and its gp3 volume. The gp3-retain
// volume goes too when nothing was ever stored in it; otherwise it stays,
// with the st1 folder, as an orphaned volume.
func (r *ClusterReconciler) Finalize(ctx context.Context, o *store.Object) error {
	if err := r.Clusters.Delete(ctx, model.K3dClusterName(r.Instance, o.ID)); err != nil {
		return err
	}
	var spec model.EKSClusterSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return err
	}
	if err := aws.RemoveClusterSecurityGroup(r.Store, spec.ClusterSecurityGroupID); err != nil {
		return err
	}
	if r.Docker == nil {
		return nil
	}
	if err := r.Docker.RemoveVolume(ctx, model.ClusterVolume(r.Instance, o.ID)); err != nil {
		return err
	}
	return r.removeEmptyRetain(ctx, o.ID)
}

// removeEmptyRetain removes the cluster's gp3-retain volume if it holds
// nothing. A volume with data is kept, as an orphan.
func (r *ClusterReconciler) removeEmptyRetain(ctx context.Context, cluster string) error {
	vol := model.ClusterRetainVolume(r.Instance, cluster)
	// Mounting a missing volume would create it.
	if names, err := r.Docker.ListVolumes(ctx, vol); err != nil || !slices.Contains(names, vol) {
		return err
	}
	code, out, err := r.Docker.RunOnce(ctx, runtime.ContainerSpec{
		Name:   vol + "-check",
		Image:  imageHelper,
		Cmd:    []string{"sh", "-c", `out=$(ls -A /v) && [ -z "$out" ]`},
		Mounts: []string{vol + ":/v:ro"},
		Labels: map[string]string{"cotton.cloud/instance": r.Instance},
	})
	if err != nil {
		return fmt.Errorf("check %s: %w", vol, err)
	}
	if code != 0 {
		if out != "" {
			return fmt.Errorf("check %s: %s", vol, out)
		}
		return nil // holds data
	}
	return r.Docker.RemoveVolume(ctx, vol)
}

// stop stops the k3d cluster, nodes included, while its environment is
// stopped. The status is kept: the endpoint comes back on start. It
// reports false for a cluster that does not exist yet.
func (r *ClusterReconciler) stop(ctx context.Context, o *store.Object) (reconcile.Outcome, bool, error) {
	name := model.K3dClusterName(r.Instance, o.ID)
	info, err := r.Clusters.Get(ctx, name)
	if err != nil || info == nil {
		return reconcile.Outcome{}, false, err
	}
	running := info.Running
	if !running {
		// A stop cut short may have left agents running.
		nodes, err := r.Clusters.Nodes(ctx, name, nil)
		if err != nil {
			return reconcile.Outcome{}, true, err
		}
		running = slices.ContainsFunc(nodes, func(n runtime.NodeInfo) bool { return n.Running })
	}
	if running {
		if err := r.Clusters.Stop(ctx, name); err != nil {
			return reconcile.Outcome{}, true, fmt.Errorf("stop %s: %w", name, err)
		}
	}
	return reconcile.Outcome{Phase: store.PhaseStopped}, true, nil
}
