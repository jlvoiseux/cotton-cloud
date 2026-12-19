package eks

import (
	"context"
	"fmt"
	"github.com/jlvoiseux/cotton_cloud/internal/environments"
	"log/slog"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// NodegroupReconciler keeps a node group's agent nodes at its desired size:
// nodes 0..desired-1 exist and run, others are removed. Scaling down
// removes the highest indices.
type NodegroupReconciler struct {
	Instance string
	Store    *store.Store
	Clusters runtime.Clusters
}

var _ reconcile.Reconciler = (*NodegroupReconciler)(nil)

func (r *NodegroupReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var spec model.EKSNodegroupSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return reconcile.Outcome{}, err
	}
	cluster, err := r.Store.Get(model.KindEKSCluster, spec.Cluster)
	if err != nil {
		return reconcile.Outcome{}, fmt.Errorf("cluster %s: %w", spec.Cluster, err)
	}
	if (cluster.Phase == store.PhaseStopped || environments.Stopped(r.Store, cluster.Tags)) && !cluster.Deleting {
		// Its nodes stop with the cluster. The flag is checked too: the
		// cluster's phase lags while its stop runs, and starting a node
		// it just stopped would leave that node running.
		return reconcile.Outcome{Phase: store.PhaseStopped}, nil
	}
	if cluster.Phase != store.PhaseActive || cluster.Deleting {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	k3dCluster := model.K3dClusterName(r.Instance, spec.Cluster)
	image, err := model.K3sImage(spec.Version)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	nodes, err := r.Clusters.Nodes(ctx, k3dCluster, map[string]string{runtime.LabelID: o.ID})
	if err != nil {
		return reconcile.Outcome{}, err
	}
	kube, err := r.Clusters.Kube(ctx, k3dCluster)
	if err != nil {
		return reconcile.Outcome{}, err
	}

	// A node's index, in its name, fixes its host ports.
	prefix := strings.TrimSuffix(model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, 0), "0")
	existing := map[int]runtime.NodeInfo{}
	for _, n := range nodes {
		i, err := strconv.Atoi(strings.TrimPrefix(n.Name, prefix))
		if err != nil || !strings.HasPrefix(n.Name, prefix) || i >= spec.DesiredSize {
			if err := r.removeNode(ctx, kube, n.Name); err != nil {
				return reconcile.Outcome{}, err
			}
			continue
		}
		existing[i] = n
	}
	var names []string
	for i := 0; i < spec.DesiredSize; i++ {
		n, ok := existing[i]
		switch {
		case !ok:
			// A node whose container vanished (deleted by hand, Docker
			// reset) leaves its Node object and k3s's node password, which
			// would refuse a new agent of the same name.
			if err := forgetNode(ctx, kube, model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, i)); err != nil {
				return reconcile.Outcome{}, err
			}
			if err := r.Clusters.AddNode(ctx, k3dCluster, r.nodeSpec(o.ID, spec, image, i)); err != nil {
				return reconcile.Outcome{}, fmt.Errorf("add node %d: %w", i, err)
			}
		case !n.Running:
			if err := r.Clusters.StartNode(ctx, n.Name); err != nil {
				return reconcile.Outcome{}, fmt.Errorf("start node %s: %w", n.Name, err)
			}
		}
		names = append(names, model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, i))
	}

	// Active once every node has registered with the cluster.
	for _, name := range names {
		if _, err := kube.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{}); err != nil {
			if apierrors.IsNotFound(err) {
				return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll,
					Status: model.EKSNodegroupStatus{Nodes: names}}, nil
			}
			return reconcile.Outcome{}, err
		}
	}
	return reconcile.Outcome{Status: model.EKSNodegroupStatus{Nodes: names}}, nil
}

func (r *NodegroupReconciler) nodeSpec(id string, spec model.EKSNodegroupSpec, image string, i int) runtime.NodeSpec {
	labels := runtime.ManagedLabels(r.Instance, model.KindEKSNodegroup, id)
	kubeLabels := map[string]string{
		model.KubeLabelNodegroup:    spec.Name,
		model.KubeLabelCapacityType: spec.CapacityType,
	}
	for k, v := range spec.Labels {
		kubeLabels[k] = v
	}
	var taints []string
	for _, t := range spec.Taints {
		taints = append(taints, t.Key+"="+t.Value+":"+model.KubeEffects[t.Effect])
	}
	ns := runtime.NodeSpec{
		Name:       model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, i),
		Image:      image,
		Labels:     labels,
		KubeLabels: kubeLabels,
		Taints:     taints,
	}
	if p := spec.UDP; p != nil {
		host := p.HostStart + i*p.Count
		kubeLabels[model.KubeLabelHostPortOffset] = strconv.Itoa(host - p.Start)
		ns.Ports = []runtime.PortRange{{HostStart: host, ContainerStart: p.Start, Count: p.Count, Protocol: "udp"}}
	}
	return ns
}

// removeNode deletes the node's container, then its Node object, which
// k3s would otherwise keep as NotReady. Its pods are rescheduled.
func (r *NodegroupReconciler) removeNode(ctx context.Context, kube kubernetes.Interface, name string) error {
	slog.Info("removing node", "node", name)
	if err := r.Clusters.DeleteNode(ctx, name); err != nil {
		return fmt.Errorf("delete node %s: %w", name, err)
	}
	return forgetNode(ctx, kube, name)
}

// forgetNode deletes a node's Node object and its k3s node password, if
// any.
func forgetNode(ctx context.Context, kube kubernetes.Interface, name string) error {
	err := kube.CoreV1().Nodes().Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete Node object %s: %w", name, err)
	}
	err = kube.CoreV1().Secrets("kube-system").Delete(ctx, name+".node-password.k3s", metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete node password of %s: %w", name, err)
	}
	return nil
}

func (r *NodegroupReconciler) Finalize(ctx context.Context, o *store.Object) error {
	var spec model.EKSNodegroupSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return err
	}
	k3dCluster := model.K3dClusterName(r.Instance, spec.Cluster)
	info, err := r.Clusters.Get(ctx, k3dCluster)
	if err != nil {
		return err
	}
	if info == nil {
		return nil // the cluster, and its nodes, are gone
	}
	nodes, err := r.Clusters.Nodes(ctx, k3dCluster, map[string]string{runtime.LabelID: o.ID})
	if err != nil {
		return err
	}
	var kube kubernetes.Interface
	if info.Running {
		if kube, err = r.Clusters.Kube(ctx, k3dCluster); err != nil {
			return err
		}
	}
	for _, n := range nodes {
		if kube == nil {
			if err := r.Clusters.DeleteNode(ctx, n.Name); err != nil {
				return err
			}
			continue
		}
		if err := r.removeNode(ctx, kube, n.Name); err != nil {
			return err
		}
	}
	return nil
}
