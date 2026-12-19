// Package eks realizes EKS clusters and node groups with k3d.
package eks

import (
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/environments"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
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
	if info != nil && info.Incomplete {
		// An interrupted create (Cotton Cloud killed, Docker restarted):
		// start over.
		slog.Warn("removing incomplete k3d cluster", "cluster", name)
		if err := r.Clusters.Delete(ctx, name); err != nil {
			return reconcile.Outcome{}, fmt.Errorf("remove incomplete cluster %s: %w", name, err)
		}
		info = nil
	}
	if info == nil {
		var registries string
		if r.Registries != nil {
			var ok bool
			if registries, ok = r.Registries(); !ok {
				return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
			}
		}
		if err := r.create(ctx, name, spec, registries); err != nil {
			return reconcile.Outcome{}, err
		}
	} else if !info.Running {
		if err := r.Clusters.Start(ctx, name); err != nil {
			return reconcile.Outcome{}, fmt.Errorf("start %s: %w", name, err)
		}
	}
	info, err = r.Clusters.Get(ctx, name)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if info == nil || !info.Running || info.Endpoint == "" {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	return reconcile.Outcome{Status: model.EKSClusterStatus{
		K3dCluster: name,
		Endpoint:   info.Endpoint,
		CAData:     base64.StdEncoding.EncodeToString(info.CAData),
	}}, nil
}

func (r *ClusterReconciler) create(ctx context.Context, name string, spec model.EKSClusterSpec, registries string) error {
	image, err := model.K3sImage(spec.Version)
	if err != nil {
		return err
	}
	args := []string{
		// EKS ships no ingress controller.
		"--disable=traefik",
		// The control plane runs no workloads; node groups do.
		"--node-taint=node-role.kubernetes.io/control-plane:NoSchedule",
		"--kube-apiserver-arg=authentication-token-webhook-config-file=" + webhookConfigPath,
		"--kube-apiserver-arg=authentication-token-webhook-version=v1",
	}
	if spec.ServiceIPv4CIDR != "" {
		dns, err := clusterDNS(spec.ServiceIPv4CIDR)
		if err != nil {
			return err
		}
		args = append(args, "--service-cidr="+spec.ServiceIPv4CIDR, "--cluster-dns="+dns)
	}
	cs := runtime.ClusterSpec{
		Name:       name,
		Image:      image,
		Network:    model.VPCNetworkName(r.Instance, spec.VPCID),
		Labels:     runtime.ManagedLabels(r.Instance, model.KindEKSCluster, strings.TrimPrefix(name, r.Instance+"-")),
		ServerArgs: args,
		Files:      []runtime.File{{Path: webhookConfigPath, Content: webhookKubeconfig(r.WebhookURL)}},
		Registries: registries,
	}
	return r.Clusters.Create(ctx, cs)
}

// clusterDNS is the tenth address of the service range, as on EKS.
func clusterDNS(cidr string) (string, error) {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", fmt.Errorf("service CIDR %q: %w", cidr, err)
	}
	ip := n.IP.To4()
	if ip == nil {
		return "", fmt.Errorf("service CIDR %q: IPv4 only", cidr)
	}
	return net.IPv4(ip[0], ip[1], ip[2], ip[3]+10).String(), nil
}

func (r *ClusterReconciler) Finalize(ctx context.Context, o *store.Object) error {
	return r.Clusters.Delete(ctx, model.K3dClusterName(r.Instance, o.ID))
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
	if info.Running {
		if err := r.Clusters.Stop(ctx, name); err != nil {
			return reconcile.Outcome{}, true, fmt.Errorf("stop %s: %w", name, err)
		}
	}
	return reconcile.Outcome{Phase: store.PhaseStopped}, true, nil
}
